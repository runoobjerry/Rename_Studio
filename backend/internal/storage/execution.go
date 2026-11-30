package storage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type driverEntry struct {
	revision int
	driver   Driver
	refs     int
	retired  bool
	closed   bool
	closeCh  chan struct{}
	closeErr error
}

// DriverLease pins a driver instance against premature closing while a caller uses it.
type DriverLease struct {
	manager *Manager
	entry   *driverEntry
	once    sync.Once
}

func (l *DriverLease) Driver() Driver { return l.entry.driver }
func (l *DriverLease) Revision() int  { return l.entry.revision }
func (l *DriverLease) Release()       { l.once.Do(func() { l.manager.releaseDriver(l.entry) }) }

// ExecutionGuard holds exclusive rename occupancy for a single storage connection.
type ExecutionGuard struct {
	manager     *Manager
	storageID   string
	reservation *renameReservation
	once        sync.Once
}

func (g *ExecutionGuard) StorageID() string { return g.storageID }
func (g *ExecutionGuard) Release() {
	g.once.Do(func() {
		m := g.manager
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.busy, g.storageID)
		m.renameReservations = slices.DeleteFunc(m.renameReservations, func(r *renameReservation) bool {
			return r == g.reservation
		})
	})
}

func (m *Manager) IsBusy(storageID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.busy[storageID]
}

func (m *Manager) AnyBusy() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.busy) > 0
}

// AcquireExecution atomically validates the connection revision and reserves exclusive
// rename occupancy. If a state commit is in flight for this connection (or a factory reset),
// AcquireExecution waits for that commit to settle before validating.
func (m *Manager) AcquireExecution(storageID string, revision int) (*ExecutionGuard, error) {
	return m.AcquireExecutionContext(context.Background(), storageID, revision)
}

func (m *Manager) AcquireExecutionContext(ctx context.Context, storageID string, revision int) (*ExecutionGuard, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.resetting || m.committing[storageID] {
			done := m.commitDone
			m.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		rec, ok := m.state.Connections[storageID]
		if !ok {
			m.mu.Unlock()
			return nil, &fault.Error{
				Code:    fault.StorageChanged,
				Message: "Storage connection was deleted; create a new preview",
			}
		}
		if rec.Revision != revision {
			m.mu.Unlock()
			return nil, &fault.Error{
				Code:    fault.StorageChanged,
				Message: "Storage connection changed; create a new preview",
			}
		}
		if m.busy[storageID] {
			m.mu.Unlock()
			return nil, storageBusyError()
		}
		m.busy[storageID] = true
		m.mu.Unlock()
		return &ExecutionGuard{manager: m, storageID: storageID}, nil
	}
}

// AcquireDriver returns a reference-counted lease for the connection's current driver.
// Callers must call lease.Release() when finished so retired drivers can close cleanly.
func (m *Manager) AcquireDriver(storageID string) (*DriverLease, error) {
	for {
		m.mu.Lock()
		rec, ok := m.state.Connections[storageID]
		if !ok {
			m.mu.Unlock()
			return nil, notFoundError()
		}
		if cached, exists := m.drivers[storageID]; exists && cached.revision == rec.Revision {
			cached.refs++
			m.mu.Unlock()
			return &DriverLease{manager: m, entry: cached}, nil
		}
		recCopy := CloneRecord(rec)
		m.mu.Unlock()

		def, err := m.registry.Definition(recCopy.ProviderType)
		if err != nil {
			return nil, err
		}
		if def.DriverFactory == nil {
			return nil, &fault.Error{
				Code:    fault.Provider,
				Message: fmt.Sprintf("Storage driver is not available for provider %q", recCopy.ProviderType),
				Details: map[string]any{"provider_type": recCopy.ProviderType},
			}
		}
		auth, err := m.Auth(storageID, false)
		if err != nil {
			return nil, err
		}
		driver, err := def.DriverFactory(recCopy, auth)
		if err != nil {
			return nil, err
		}

		m.mu.Lock()
		cur, exists := m.state.Connections[storageID]
		if !exists || cur.Revision != recCopy.Revision {
			m.mu.Unlock()
			_ = driver.Close()
			if !exists {
				return nil, notFoundError()
			}
			continue
		}
		if cached, ok := m.drivers[storageID]; ok && cached.revision == cur.Revision {
			cached.refs++
			m.mu.Unlock()
			_ = driver.Close()
			return &DriverLease{manager: m, entry: cached}, nil
		}
		entry := &driverEntry{
			revision: cur.Revision,
			driver:   driver,
			refs:     1,
			closeCh:  make(chan struct{}),
		}
		m.drivers[storageID] = entry
		m.mu.Unlock()

		return &DriverLease{manager: m, entry: entry}, nil
	}
}

func (m *Manager) releaseDriver(entry *driverEntry) {
	shouldClose := false
	m.mu.Lock()
	entry.refs--
	if entry.retired && entry.refs == 0 && !entry.closed {
		entry.closed = true
		shouldClose = true
	}
	m.mu.Unlock()

	if shouldClose {
		m.closeDriverEntry(entry)
	}
}

// retireDriverLocked removes a driver from the cache and tracks it for closing.
// Returns the entry if it can be closed immediately (refs == 0); otherwise nil.
func (m *Manager) retireDriverLocked(storageID string) *driverEntry {
	entry, ok := m.drivers[storageID]
	if !ok {
		return nil
	}
	delete(m.drivers, storageID)
	entry.retired = true
	m.closingDrivers[entry] = struct{}{}
	if entry.refs == 0 && !entry.closed {
		entry.closed = true
		return entry
	}
	return nil
}

func (m *Manager) closeDriverEntry(entry *driverEntry) {
	entry.closeErr = entry.driver.Close()
	close(entry.closeCh)
	m.mu.Lock()
	delete(m.closingDrivers, entry)
	m.mu.Unlock()
}

// Close retires all active drivers and waits for in-flight driver leases to finish closing.
func (m *Manager) Close(ctx context.Context) error {
	var immediate []*driverEntry
	var waitEntries []*driverEntry

	m.mu.Lock()
	for id := range m.drivers {
		if entry := m.retireDriverLocked(id); entry != nil {
			immediate = append(immediate, entry)
		}
	}
	for entry := range m.closingDrivers {
		waitEntries = append(waitEntries, entry)
	}
	m.mu.Unlock()

	for _, entry := range immediate {
		m.closeDriverEntry(entry)
	}

	var errs []error
	for _, entry := range waitEntries {
		select {
		case <-entry.closeCh:
			if entry.closeErr != nil {
				errs = append(errs, entry.closeErr)
			}
		default:
			select {
			case <-entry.closeCh:
				if entry.closeErr != nil {
					errs = append(errs, entry.closeErr)
				}
			case <-ctx.Done():
				errs = append(errs, ctx.Err())
				return errors.Join(errs...)
			}
		}
	}
	return errors.Join(errs...)
}
