package storage

import "os"

// RenameResource identifies a file or its directory across storage connections.
type RenameResource struct {
	Drive string
	ID    string
}

// RenameScope describes the resources a whole execution must hold while
// checking and writing. An exclusive scope conflicts with every scope of its provider.
type RenameScope struct {
	Resources map[RenameResource]struct{}
	LocalRoot []os.FileInfo
	Exclusive bool
}

type renameReservation struct {
	provider string
	scope    RenameScope
}

func (a RenameScope) overlaps(b RenameScope) bool {
	if a.Exclusive || b.Exclusive {
		return true
	}
	if len(a.LocalRoot) > 0 && len(b.LocalRoot) > 0 {
		for _, parent := range a.LocalRoot {
			if os.SameFile(parent, b.LocalRoot[0]) {
				return true
			}
		}
		for _, parent := range b.LocalRoot {
			if os.SameFile(parent, a.LocalRoot[0]) {
				return true
			}
		}
	}
	for resource := range a.Resources {
		if _, match := b.Resources[resource]; match {
			return true
		}
	}
	return false
}

// ReserveRename adds resource-level occupancy after the connection has been pinned.
// The provider may obtain filesystem identities outside the manager lock.
func (g *ExecutionGuard) ReserveRename(fileID string, sources []FileItem) error {
	m := g.manager
	m.mu.RLock()
	record := CloneRecord(m.state.Connections[g.storageID])
	m.mu.RUnlock()
	def, err := m.registry.Definition(record.ProviderType)
	if err != nil || def.RenameScope == nil {
		return err
	}
	scope := def.RenameScope(record, fileID, sources)

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, active := range m.renameReservations {
		if active.provider == record.ProviderType && scope.overlaps(active.scope) {
			return storageBusyError()
		}
	}
	g.reservation = &renameReservation{provider: record.ProviderType, scope: scope}
	m.renameReservations = append(m.renameReservations, g.reservation)
	return nil
}

// InvalidateAliasCaches fences older reads and clears affected entries on sibling connections.
func (g *ExecutionGuard) InvalidateAliasCaches() {
	reservation := g.reservation
	if reservation == nil {
		return
	}
	m := g.manager
	def, _ := m.registry.Definition(reservation.provider)
	m.mu.RLock()
	var others []Record
	for id, record := range m.state.Connections {
		if id != g.storageID && record.ProviderType == reservation.provider {
			others = append(others, CloneRecord(record))
		}
	}
	m.mu.RUnlock()

	scope := reservation.scope
	for _, record := range others {
		switch {
		case scope.Exclusive:
			m.cache.InvalidateConnection(record.StorageID)
		case len(scope.LocalRoot) > 0:
			if scope.overlaps(def.RenameScope(record, "", nil)) {
				m.cache.InvalidateConnection(record.StorageID)
			}
		case len(scope.Resources) > 0:
			m.cache.InvalidateRenameResources(record.StorageID, scope.Resources)
		}
	}
}
