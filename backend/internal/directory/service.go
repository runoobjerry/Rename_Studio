package directory

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// Mode controls how DirectoryService interacts with the directory cache.
type Mode string

const (
	// ModeCached serves normal browsing from cache and coalesces concurrent misses.
	ModeCached Mode = "cached"
	// ModeRefresh forces a live metadata, ancestry, and content read and reconciles cache.
	ModeRefresh Mode = "refresh"
	// ModeNavigate forces a live read while allowing reuse of cached root/ancestor prefixes.
	ModeNavigate Mode = "navigate"
	// ModeVerify reads live direct children for pre-write verification without touching cache.
	ModeVerify Mode = "verify"
)

// ListOptions configures a single DirectoryService.ListDirectory request.
type ListOptions struct {
	Mode           Mode
	ParentLocation *storage.Location
}

// StorageManager is the narrow storage port required by DirectoryService.
type StorageManager interface {
	Revision(storageID string) (int, error)
	DirectoryCacheEnabled(storageID string) (bool, error)
	EnsureMutable(storageID string) error
	AcquireDriver(storageID string) (*storage.DriverLease, error)
}

// ServiceOptions configures optional DirectoryService collaborators.
type ServiceOptions struct {
	Logger *logging.Logger
}

type readState struct {
	key        DirectoryKey
	generation uint64
	abandoned  bool
	borrowed   map[string]struct{}
	expiresAt  *time.Time
}

type flight struct {
	read   *readState
	cancel context.CancelFunc
	doneCh chan struct{}

	// Protected by Service.cache.mu.
	waiters int
	done    bool
	result  storage.DirectoryListing
	err     error
}

// Service coordinates directory listing reads, in-flight request coalescing,
// ancestor/hint reuse, generation fencing, and write-time cache reconciliation.
type Service struct {
	manager StorageManager
	cache   *Cache
	logger  *logging.Logger

	// Protected by cache.mu so flight placeholders, waiter counts, write flags,
	// generation counters, and cache publication share one atomic boundary.
	flights map[DirectoryKey]*flight
	writing map[string]int
}

// NewService creates a DirectoryService backed by manager and cache.
func NewService(manager StorageManager, cache *Cache, opts ServiceOptions) *Service {
	return &Service{
		manager: manager,
		cache:   cache,
		logger:  opts.Logger,
		flights: make(map[DirectoryKey]*flight),
		writing: make(map[string]int),
	}
}

// Cache returns the underlying DirectoryCache instance.
func (s *Service) Cache() *Cache { return s.cache }

func (s *Service) log(level slog.Level, module, format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(level, module, format, args...)
	}
}

// InvalidateRename invalidates affected cached subtrees/parents and advances
// the storage generation so concurrent reads cannot repopulate stale entries.
func (s *Service) InvalidateRename(storageID string, scope *RenameCacheScope) {
	snap := scope.snapshot()
	s.cache.mu.Lock()
	s.cache.applyRenameLocked(storageID, snap, nil, s.cache.now())
	s.cache.advanceGenerationLocked(storageID)
	s.cache.mu.Unlock()
	s.log(slog.LevelDebug, "Cache", "Rename directory entries invalidated storage_id=%s", storageID)
}

// WithWrite executes fn while fencing concurrent reads and hiding cached listings
// for storageID. On normal nil return it reconciles or patches cache from scope;
// on returned error or panic it conservatively invalidates the connection's cache.
func (s *Service) WithWrite(storageID string, revision int, scope *RenameCacheScope, fn func() error) error {
	s.cache.mu.Lock()
	s.cache.advanceGenerationLocked(storageID)
	s.writing[storageID]++
	s.cache.mu.Unlock()

	completed := false
	var writeErr error
	defer func() {
		snap := scope.snapshot()
		s.cache.mu.Lock()
		if !completed || writeErr != nil {
			s.cache.invalidateLocked(storageID, s.cache.now())
		} else {
			s.cache.finishRenameLocked(storageID, revision, snap, s.cache.now())
		}
		if s.writing[storageID] <= 1 {
			delete(s.writing, storageID)
		} else {
			s.writing[storageID]--
		}
		s.cache.mu.Unlock()
		if !completed || writeErr != nil {
			s.log(slog.LevelDebug, "Cache", "Directory entries invalidated after interrupted write storage_id=%s", storageID)
		}
	}()

	writeErr = fn()
	completed = true
	return writeErr
}

// ListSiblings lists the direct items of item's parent directory using ModeCached.
func (s *Service) ListSiblings(ctx context.Context, storageID string, item storage.FileItem) ([]storage.FileItem, error) {
	listing, err := s.ListDirectory(ctx, storageID, item.ParentDirectory(), ListOptions{Mode: ModeCached})
	if err != nil {
		return nil, err
	}
	return listing.Items, nil
}

// ListDirectory reads a directory listing according to opts.Mode.
func (s *Service) ListDirectory(
	ctx context.Context,
	storageID string,
	loc storage.Location,
	opts ListOptions,
) (storage.DirectoryListing, error) {
	mode := opts.Mode
	if mode == "" {
		mode = ModeCached
	}
	rev, err := s.manager.Revision(storageID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	cacheEnabled, err := s.manager.DirectoryCacheEnabled(storageID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}

	key := DirectoryKey{
		StorageID: storageID,
		Revision:  rev,
		Location:  loc,
	}

	if mode != ModeCached {
		return s.readLive(ctx, key, mode, cacheEnabled, opts.ParentLocation)
	}
	if !cacheEnabled {
		return s.fetch(ctx, key, ModeCached, nil, nil)
	}

	return s.readCached(ctx, key, opts.ParentLocation)
}

func (s *Service) readCached(
	ctx context.Context,
	key DirectoryKey,
	parentLocation *storage.Location,
) (storage.DirectoryListing, error) {
	s.cache.mu.Lock()
	// Leave old listings in place for reconciliation, hidden from cached reads during the write.
	if s.writing[key.StorageID] > 0 {
		s.cache.mu.Unlock()
		return s.fetch(ctx, key, ModeCached, nil, nil)
	}
	// Only canonical locations are cached; aliases resolve via findLocked or live reads.
	if listing, ok := s.cache.getLocked(key, s.cache.now()); ok {
		s.cache.mu.Unlock()
		s.log(slog.LevelDebug, "Cache", "Directory cache hit storage_id=%s", key.StorageID)
		return listing, nil
	}

	gen := s.cache.generationLocked(key.StorageID)
	fl := s.flights[key]
	if fl == nil || fl.read.generation != gen {
		read := &readState{key: key, generation: gen}
		flightCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		fl = &flight{
			read:    read,
			cancel:  cancel,
			doneCh:  make(chan struct{}),
			waiters: 1,
		}
		s.flights[key] = fl
		s.cache.mu.Unlock()
		s.log(slog.LevelDebug, "Cache", "Directory cache miss storage_id=%s", key.StorageID)
		go s.runFill(flightCtx, fl, storage.ClonePtr(parentLocation))
	} else {
		fl.waiters++
		s.cache.mu.Unlock()
		s.log(slog.LevelDebug, "Cache", "Joined an in-flight directory read storage_id=%s", key.StorageID)
	}

	return s.waitFlight(ctx, key, fl)
}

func (s *Service) waitFlight(ctx context.Context, key DirectoryKey, fl *flight) (storage.DirectoryListing, error) {
	select {
	case <-fl.doneCh:
		s.cache.mu.Lock()
		fl.waiters--
		listing, err := fl.result, fl.err
		s.cache.mu.Unlock()
		if err != nil {
			return storage.DirectoryListing{}, err
		}
		// Authorization or revision can change between the shared task finishing and this waiter resuming.
		if err := s.checkRevision(key); err != nil {
			return storage.DirectoryListing{}, err
		}
		return storage.CloneDirectoryListing(listing), nil

	case <-ctx.Done():
		var cancelFlight context.CancelFunc
		s.cache.mu.Lock()
		fl.waiters--
		if fl.waiters == 0 && !fl.done {
			fl.read.abandoned = true
			if s.flights[key] == fl {
				delete(s.flights, key)
			}
			cancelFlight = fl.cancel
		}
		s.cache.mu.Unlock()
		if cancelFlight != nil {
			cancelFlight()
		}
		return storage.DirectoryListing{}, ctx.Err()
	}
}

func (s *Service) runFill(ctx context.Context, fl *flight, parentLocation *storage.Location) {
	defer fl.cancel()
	listing, err := s.fill(ctx, fl.read, parentLocation)

	s.cache.mu.Lock()
	if err == nil {
		s.rememberLocked(fl.read, listing, false)
	}
	fl.result = listing
	fl.err = err
	fl.done = true
	// An older task must not remove a replacement flight registered under the same key.
	if s.flights[fl.read.key] == fl {
		delete(s.flights, fl.read.key)
	}
	close(fl.doneCh)
	s.cache.mu.Unlock()
}

func (s *Service) fill(
	ctx context.Context,
	read *readState,
	parentLocation *storage.Location,
) (storage.DirectoryListing, error) {
	var hint *storage.DirectoryHint
	s.cache.mu.Lock()
	if s.canPublishLocked(read) {
		var exp time.Time
		hint, exp = s.hintLocked(read.key, parentLocation, s.cache.now())
		if hint != nil {
			read.expiresAt = &exp
		}
	}
	s.cache.mu.Unlock()

	listing, err := s.fetch(ctx, read.key, ModeCached, hint, s.ancestorLookup(read))
	if err != nil {
		if !isDirectoryFailure(err) {
			return storage.DirectoryListing{}, err
		}
		if revErr := s.invalidateFailedRead(read, hint, nil, true); revErr != nil {
			return storage.DirectoryListing{}, revErr
		}
		if hint == nil && len(read.borrowed) == 0 {
			return storage.DirectoryListing{}, err
		}
		read.expiresAt = nil
		return s.fetch(ctx, read.key, ModeCached, nil, nil)
	}
	return listing, nil
}

func (s *Service) readLive(
	ctx context.Context,
	key DirectoryKey,
	mode Mode,
	cacheEnabled bool,
	parentLocation *storage.Location,
) (storage.DirectoryListing, error) {
	if mode == ModeVerify {
		return s.fetch(ctx, key, ModeVerify, nil, nil)
	}
	if err := s.manager.EnsureMutable(key.StorageID); err != nil {
		return storage.DirectoryListing{}, err
	}

	s.cache.mu.Lock()
	read := &readState{
		key:        key,
		generation: s.cache.advanceGenerationLocked(key.StorageID),
	}
	s.cache.mu.Unlock()

	var lookup storage.AncestorLookup
	if mode == ModeNavigate && cacheEnabled {
		lookup = s.ancestorLookup(read)
	}
	listing, err := s.fetch(ctx, key, mode, nil, lookup)
	if err != nil {
		if !isDirectoryFailure(err) {
			return storage.DirectoryListing{}, err
		}
		if cacheEnabled {
			var pLoc *storage.Location
			if mode == ModeRefresh {
				pLoc = parentLocation
			}
			if revErr := s.invalidateFailedRead(read, nil, pLoc, false); revErr != nil {
				return storage.DirectoryListing{}, revErr
			}
		}
		if mode != ModeNavigate || len(read.borrowed) == 0 {
			return storage.DirectoryListing{}, err
		}
		read.expiresAt = nil
		listing, err = s.fetch(ctx, key, mode, nil, nil)
		if err != nil {
			return storage.DirectoryListing{}, err
		}
	}

	// Generation check, refresh reconciliation, and publication share one atomic critical section.
	s.cache.mu.Lock()
	if !s.canPublishLocked(read) {
		s.cache.mu.Unlock()
		return storage.DirectoryListing{}, &fault.Error{
			Code:    fault.StorageBusy,
			Message: "Directory changed during refresh; refresh again",
		}
	}
	if cacheEnabled {
		if mode == ModeRefresh && s.cache.reconcileRefreshLocked(key, listing, s.cache.now()) {
			read.generation = s.cache.advanceGenerationLocked(key.StorageID)
		}
		s.rememberLocked(read, listing, true)
	}
	s.cache.mu.Unlock()
	return listing, nil
}

func (s *Service) canPublishLocked(read *readState) bool {
	return !read.abandoned && read.generation == s.cache.generationLocked(read.key.StorageID)
}

func (s *Service) rememberLocked(read *readState, listing storage.DirectoryListing, replaceExisting bool) {
	if !s.canPublishLocked(read) {
		return
	}
	loc := read.key.Location
	if listing.Location != nil {
		loc = *listing.Location
	}
	key := DirectoryKey{
		StorageID: read.key.StorageID,
		Revision:  read.key.Revision,
		Location:  loc,
	}
	now := s.cache.now()
	// Unknown aliases can race in one generation. Keep the first valid canonical
	// snapshot rather than letting a late ordinary read overwrite it.
	if !replaceExisting {
		if _, exists := s.cache.expiresAtLocked(key, now); exists {
			return
		}
	}
	s.cache.putLocked(key, listing, read.expiresAt, now)
}

func (s *Service) ancestorLookup(read *readState) storage.AncestorLookup {
	return func(id string, isRoot bool) *storage.DirectoryAncestry {
		s.cache.mu.Lock()
		if !s.canPublishLocked(read) {
			s.cache.mu.Unlock()
			return nil
		}
		result := s.cache.ancestorLocked(read.key.StorageID, read.key.Revision, id, isRoot, s.cache.now())
		if result == nil {
			s.cache.mu.Unlock()
			return nil
		}
		if result.ExpiresAt != nil {
			exp := *result.ExpiresAt
			if read.expiresAt == nil || exp.Before(*read.expiresAt) {
				read.expiresAt = &exp
			}
		}
		if !isRoot && len(result.Chain) > 0 {
			if read.borrowed == nil {
				read.borrowed = make(map[string]struct{})
			}
			read.borrowed[result.Chain[len(result.Chain)-1].ID] = struct{}{}
		}
		s.cache.mu.Unlock()
		s.log(slog.LevelDebug, "Cache", "Reused a cached directory ancestor storage_id=%s", read.key.StorageID)
		return result
	}
}

func (s *Service) hintLocked(key DirectoryKey, parentLocation *storage.Location, now time.Time) (*storage.DirectoryHint, time.Time) {
	if key.Location.Kind != storage.LocationID || parentLocation == nil || *parentLocation == key.Location {
		return nil, time.Time{}
	}
	_, entry := s.cache.findLocked(DirectoryKey{
		StorageID: key.StorageID,
		Revision:  key.Revision,
		Location:  *parentLocation,
	}, now, true)
	if entry == nil {
		return nil, time.Time{}
	}
	parent := entry.listing
	if parent.DirectoryID == nil || *parent.DirectoryID == "" || parent.Location == nil {
		return nil, time.Time{}
	}
	folder, ok := findChildFolder(parent, key.Location.Value)
	if !ok {
		return nil, time.Time{}
	}
	breadcrumbs := getBreadcrumbs(parent)
	if len(breadcrumbs) == 0 || folder.ParentLocation == nil {
		return nil, time.Time{}
	}
	if *folder.ParentLocation != *parent.Location && *folder.ParentLocation != storage.IDLocation(*parent.DirectoryID) {
		return nil, time.Time{}
	}
	var rootID *string
	switch {
	case parent.RootID != "":
		r := parent.RootID
		rootID = &r
	case entry.ancestry != nil && len(entry.ancestry.Chain) > 0:
		r := entry.ancestry.Chain[0].ID
		rootID = &r
	case parent.Location.Kind == storage.LocationRoot:
		rootID = storage.ClonePtr(parent.DirectoryID)
	}
	return &storage.DirectoryHint{
		Folder:            storage.CloneFileItem(folder),
		ParentID:          *parent.DirectoryID,
		ParentLocation:    *parent.Location,
		ParentPath:        parent.Path,
		ParentBreadcrumbs: slices.Clone(breadcrumbs),
		DriveID:           storage.ClonePtr(parent.DriveID),
		RootID:            rootID,
	}, entry.expiresAt
}

func (s *Service) invalidateFailedRead(
	read *readState,
	hint *storage.DirectoryHint,
	parentLocation *storage.Location,
	preserveCached bool,
) error {
	if err := s.checkRevision(read.key); err != nil {
		return err
	}

	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()

	locKind := read.key.Location.Kind
	if !s.canPublishLocked(read) || (locKind != storage.LocationID && locKind != storage.LocationRoot) {
		return nil
	}
	now := s.cache.now()
	// A cache miss may race a successful read through an unknown root alias.
	if preserveCached {
		if _, exists := s.cache.expiresAtLocked(read.key, now); exists {
			return nil
		}
	}
	effectiveHint := hint
	if effectiveHint == nil && parentLocation != nil {
		effectiveHint, _ = s.hintLocked(read.key, parentLocation, now)
	}
	var invParent *storage.Location
	if effectiveHint != nil {
		p := effectiveHint.ParentLocation
		invParent = &p
	}
	s.cache.invalidateDirectoryLocked(read.key, invParent, now)
	if len(read.borrowed) > 0 {
		s.cache.applyRenameLocked(read.key.StorageID, scopeSnapshot{folderIDs: read.borrowed}, nil, now)
	}
	// This read owns the invalidation and may publish its unhinted retry.
	read.generation = s.cache.advanceGenerationLocked(read.key.StorageID)
	return nil
}

func (s *Service) fetch(
	ctx context.Context,
	key DirectoryKey,
	mode Mode,
	hint *storage.DirectoryHint,
	lookup storage.AncestorLookup,
) (storage.DirectoryListing, error) {
	started := time.Now()
	lease, err := s.manager.AcquireDriver(key.StorageID)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	defer lease.Release()
	if lease.Revision() != key.Revision {
		return storage.DirectoryListing{}, storageChangedError()
	}

	opts := storage.DirectoryReadOptions{
		Hint:           hint,
		AncestorLookup: lookup,
		ReuseTarget:    mode == ModeCached && lookup != nil,
		Verify:         mode == ModeVerify,
	}
	listing, err := lease.Driver().ReadDirectory(ctx, key.Location, opts)
	if err != nil {
		return storage.DirectoryListing{}, err
	}
	if err := s.checkRevision(key); err != nil {
		return storage.DirectoryListing{}, err
	}

	level := slog.LevelInfo
	if mode == ModeVerify {
		level = slog.LevelDebug
	}
	s.log(level, "Directory", "Directory loaded successfully mode=%s item_count=%d duration_ms=%.2f storage_id=%s",
		mode, len(listing.Items), float64(time.Since(started))/float64(time.Millisecond), key.StorageID)

	out := storage.CloneDirectoryListing(listing)
	sid := key.StorageID
	rev := key.Revision
	out.StorageID = &sid
	out.Revision = &rev
	return out, nil
}

func (s *Service) checkRevision(key DirectoryKey) error {
	rev, err := s.manager.Revision(key.StorageID)
	if err != nil {
		return err
	}
	if rev != key.Revision {
		return storageChangedError()
	}
	return nil
}

func storageChangedError() error {
	return &fault.Error{
		Code:    fault.StorageChanged,
		Message: "Storage changed while reading the directory",
	}
}

func isDirectoryFailure(err error) bool {
	if errors.Is(err, storage.ErrDirectoryMetadataConflict) {
		return true
	}
	if fe, ok := errors.AsType[*fault.Error](err); ok {
		switch fe.Code {
		case fault.NotFound, fault.PermissionDenied, fault.Validation:
			return true
		}
	}
	return false
}
