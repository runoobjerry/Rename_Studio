// Package directory implements directory listing caching, in-flight request
// coalescing, ancestor indexing, and write-time cache reconciliation.
package directory

import (
	"errors"
	"maps"
	"sync"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type renameUpdate struct {
	parent       storage.Location
	originalName string
	current      storage.RenameFile
}

// RenameCacheScope collects per-item rename outcomes so DirectoryCache can
// either patch unaffected parent listings or invalidate affected subtrees
// without extra provider reads. Safe for concurrent observation during
// multi-batch rename execution.
type RenameCacheScope struct {
	mu             sync.Mutex
	staleParents   map[storage.Location]struct{}
	folderIDs      map[string]struct{}
	outcomeUnknown bool
	updates        map[string]renameUpdate
}

// NewRenameCacheScope constructs a scope pre-seeded with known candidate folder
// IDs so renamed folders still invalidate descendants even if result metadata
// disagrees about item type.
func NewRenameCacheScope(folderIDs ...string) *RenameCacheScope {
	s := &RenameCacheScope{
		staleParents: make(map[storage.Location]struct{}),
		folderIDs:    make(map[string]struct{}, len(folderIDs)),
		updates:      make(map[string]renameUpdate),
	}
	for _, id := range folderIDs {
		if id != "" {
			s.folderIDs[id] = struct{}{}
		}
	}
	return s
}

// MarkStaleParent records a parent directory location whose cached listing
// should be invalidated without patching (for example after revalidation detects
// external changes).
func (s *RenameCacheScope) MarkStaleParent(parent storage.Location) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.staleParents == nil {
		s.staleParents = make(map[storage.Location]struct{})
	}
	s.staleParents[parent] = struct{}{}
}

// ObserveFile records a confirmed or unconfirmed item metadata outcome for fileID.
func (s *RenameCacheScope) ObserveFile(
	fileID string,
	parent storage.Location,
	originalName string,
	current storage.RenameFile,
	targetConfirmed bool,
) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if current.IsDirectory {
		if s.folderIDs == nil {
			s.folderIDs = make(map[string]struct{})
		}
		if fileID != "" {
			s.folderIDs[fileID] = struct{}{}
		}
		if current.ID != "" {
			s.folderIDs[current.ID] = struct{}{}
		}
		if current.Location != nil && current.Location.Kind == storage.LocationID && current.Location.Value != "" {
			s.folderIDs[current.Location.Value] = struct{}{}
		}
	}
	if targetConfirmed {
		if s.updates == nil {
			s.updates = make(map[string]renameUpdate)
		}
		s.updates[fileID] = renameUpdate{
			parent:       parent,
			originalName: originalName,
			current:      storage.CloneRenameFile(current),
		}
		return
	}
	if s.staleParents == nil {
		s.staleParents = make(map[storage.Location]struct{})
	}
	s.staleParents[parent] = struct{}{}
	if current.ParentLocation != nil {
		s.staleParents[*current.ParentLocation] = struct{}{}
	}
}

// ObserveError records a failed or unknown rename outcome for fileID.
func (s *RenameCacheScope) ObserveError(fileID string, parent storage.Location, err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	fe, ok := errors.AsType[*fault.Error](err)
	if !ok || fe.Code == fault.RenameOutcomeUnknown {
		s.outcomeUnknown = true
		return
	}
	_, hasActualName := fe.Details["actual_name"]
	if fe.Code == fault.NotFound || hasActualName {
		if s.staleParents == nil {
			s.staleParents = make(map[storage.Location]struct{})
		}
		s.staleParents[parent] = struct{}{}
		if fileID != "" {
			if s.folderIDs == nil {
				s.folderIDs = make(map[string]struct{})
			}
			s.folderIDs[fileID] = struct{}{}
		}
		return
	}
	// Explicitly rejected without observed external change; source folder was not renamed.
	delete(s.folderIDs, fileID)
}

type scopeSnapshot struct {
	staleParents   map[storage.Location]struct{}
	folderIDs      map[string]struct{}
	outcomeUnknown bool
	updates        map[string]renameUpdate
}

func (s *RenameCacheScope) snapshot() scopeSnapshot {
	if s == nil {
		return scopeSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	return scopeSnapshot{
		staleParents:   maps.Clone(s.staleParents),
		folderIDs:      maps.Clone(s.folderIDs),
		outcomeUnknown: s.outcomeUnknown,
		updates:        maps.Clone(s.updates),
	}
}
