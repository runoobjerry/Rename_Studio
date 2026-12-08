package rename

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rules"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

// ServiceOptions configures optional PreviewService collaborators.
type ServiceOptions struct {
	Logger *logging.Logger
}

// EvaluateOptions supplies pre-fetched source items and siblings (used during
// pre-write revalidation to avoid redundant directory reads).
type EvaluateOptions struct {
	Files    []storage.FileItem
	Siblings []storage.FileItem
}

// PreviewService computes read-only rename previews and stores revision-bound snapshots.
type PreviewService struct {
	manager     StorageManager
	directories DirectoryService
	engine      RuleEngine
	store       *PreviewStore
	logger      *logging.Logger
}

// NewPreviewService constructs a PreviewService.
func NewPreviewService(
	manager StorageManager,
	directories DirectoryService,
	engine RuleEngine,
	store *PreviewStore,
	opts ServiceOptions,
) *PreviewService {
	return &PreviewService{
		manager:     manager,
		directories: directories,
		engine:      engine,
		store:       store,
		logger:      opts.Logger,
	}
}

// Store returns the underlying PreviewStore.
func (s *PreviewService) Store() *PreviewStore { return s.store }

func (s *PreviewService) log(level slog.Level, format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(level, "Preview", format, args...)
	}
}

// Preview evaluates a rename request without modifying files, checks connection
// revision and reset epoch, saves the snapshot, and releases PreviousPreviewID
// only after the new snapshot is stored.
func (s *PreviewService) Preview(ctx context.Context, req PreviewRequest) (PreviewResponse, error) {
	started := time.Now()
	def, err := s.manager.ProviderDefinition(req.StorageID)
	if err != nil {
		return PreviewResponse{}, err
	}
	if !def.Info.CanRename {
		return PreviewResponse{}, &fault.Error{
			Code:    fault.Validation,
			Message: "This storage does not support rename previews",
		}
	}
	epoch := s.store.Epoch()
	revision, err := s.manager.Revision(req.StorageID)
	if err != nil {
		return PreviewResponse{}, err
	}

	working := req

	evalStart := time.Now()
	items, files, valid, err := s.evaluate(ctx, &working, EvaluateOptions{})
	s.logPhase(req.StorageID, "evaluate", len(req.FileIDs), evalStart)
	if err != nil {
		return PreviewResponse{}, err
	}

	curRev, err := s.manager.Revision(req.StorageID)
	if err != nil {
		if fe, ok := errors.AsType[*fault.Error](err); ok && fe.Code == fault.NotFound {
			return PreviewResponse{}, previewConnectionChangedError()
		}
		return PreviewResponse{}, err
	}
	if curRev != revision {
		return PreviewResponse{}, previewConnectionChangedError()
	}

	snapStart := time.Now()
	resp, saved := s.store.SaveIfEpoch(epoch, working, items, valid, files, revision, req.PreviousPreviewID)
	s.logPhase(req.StorageID, "snapshot", len(files), snapStart)
	if !saved {
		return PreviewResponse{}, previewConnectionChangedError()
	}

	changedCount, conflictCount := 0, 0
	for _, item := range items {
		if item.Changed {
			changedCount++
		}
		if item.Conflict {
			conflictCount++
		}
	}
	s.log(
		slog.LevelInfo,
		"Rename preview generated item_count=%d changed=%d conflicts=%d valid=%t duration_ms=%.2f storage_id=%s operation_id=%s",
		len(items), changedCount, conflictCount, valid, elapsedMS(started), req.StorageID, resp.PreviewID,
	)
	return resp, nil
}

// Evaluate computes preview items without saving a snapshot.
func (s *PreviewService) Evaluate(
	ctx context.Context,
	req PreviewRequest,
	opts EvaluateOptions,
) ([]PreviewItem, []storage.FileItem, bool, error) {
	return s.evaluate(ctx, &req, opts)
}

func (s *PreviewService) evaluate(
	ctx context.Context,
	req *PreviewRequest,
	opts EvaluateOptions,
) ([]PreviewItem, []storage.FileItem, bool, error) {
	lease, err := s.manager.AcquireDriver(req.StorageID)
	if err != nil {
		return nil, nil, false, err
	}
	defer lease.Release()
	driver := lease.Driver()

	if dupIDs := duplicateStrings(req.FileIDs); len(dupIDs) > 0 {
		return nil, nil, false, &fault.Error{
			Code:    fault.Validation,
			Message: "Duplicate file IDs are not allowed",
			Details: map[string]any{
				"reason":   "PREVIEW_DUPLICATE_FILE_IDS",
				"file_ids": dupIDs,
			},
		}
	}

	files := opts.Files
	var prefetchedSiblings []storage.FileItem
	if files == nil && req.Location != nil {
		// When the caller knows the parent directory, one listing supplies both
		// source metadata and the full sibling set for conflict detection.
		phaseStart := time.Now()
		listing, listErr := s.directories.ListDirectory(ctx, req.StorageID, *req.Location, directory.ListOptions{
			Mode: directory.ModeCached,
		})
		s.logPhase(req.StorageID, "source_directory", len(req.FileIDs), phaseStart)
		if listErr != nil {
			return nil, nil, false, listErr
		}
		prefetchedSiblings = listing.Items
		if listing.Location != nil {
			req.Location = new(*listing.Location)
		}
		byID := make(map[string]storage.FileItem, len(prefetchedSiblings))
		for _, item := range prefetchedSiblings {
			byID[item.ID] = item
		}
		var missingIDs []string
		files = make([]storage.FileItem, 0, len(req.FileIDs))
		for _, id := range req.FileIDs {
			item, ok := byID[id]
			if !ok {
				missingIDs = append(missingIDs, id)
				continue
			}
			files = append(files, item)
		}
		if len(missingIDs) > 0 {
			return nil, nil, false, &fault.Error{
				Code:    fault.Validation,
				Message: "Selected items are not present in the requested directory",
				Details: map[string]any{
					"reason":   "PREVIEW_ITEMS_NOT_IN_DIRECTORY",
					"file_ids": missingIDs,
				},
			}
		}
	} else if files == nil {
		phaseStart := time.Now()
		loaded, metaErr := driver.GetMetadataMany(ctx, req.FileIDs)
		s.logPhase(req.StorageID, "source_metadata", len(req.FileIDs), phaseStart)
		if metaErr != nil {
			return nil, nil, false, metaErr
		}
		files = loaded
	}

	s.log(slog.LevelDebug, "Calculating rename candidates rule_count=%d storage_id=%s", len(req.Rules), req.StorageID)
	ruleStart := time.Now()
	var candidates []string
	if req.TargetName != nil {
		if len(files) != 1 {
			s.logPhase(req.StorageID, "rules", len(files), ruleStart)
			return nil, nil, false, &fault.Error{
				Code:    fault.Validation,
				Message: "A target name requires exactly one selected item",
			}
		}
		candidates = []string{*req.TargetName}
	} else {
		ruleItems := make([]rules.Item, len(files))
		for i, item := range files {
			ruleItems[i] = rules.Item{
				Name:        item.Name,
				IsDirectory: item.IsDirectory,
			}
		}
		applied, ruleErr := s.engine.Apply(req.Rules, ruleItems)
		if ruleErr != nil {
			s.logPhase(req.StorageID, "rules", len(files), ruleStart)
			return nil, nil, false, ruleErr
		}
		candidates = applied
	}
	normalizedTargets := make([]string, len(candidates))
	for i, name := range candidates {
		normalizedTargets[i] = driver.NormalizeName(name)
	}
	s.logPhase(req.StorageID, "rules", len(files), ruleStart)

	siblings := opts.Siblings
	conflictStart := time.Now()
	if siblings == nil {
		if prefetchedSiblings != nil {
			siblings = prefetchedSiblings
		} else {
			loadedSiblings, sibErr := s.directories.ListSiblings(ctx, req.StorageID, files[0])
			if sibErr != nil {
				s.logPhase(req.StorageID, "conflict_directory", len(files), conflictStart)
				return nil, nil, false, sibErr
			}
			siblings = loadedSiblings
		}
	}
	s.logPhase(req.StorageID, "conflict_directory", len(files), conflictStart)

	valStart := time.Now()
	targetCounts := make(map[string]int, len(normalizedTargets))
	for _, norm := range normalizedTargets {
		targetCounts[norm]++
	}

	// Any target occupied by another item in the directory conflicts, including
	// items selected for renaming in the same batch (swap/cycle/chain).
	type nameOwner struct {
		id       string
		multiple bool
	}
	nameOwners := make(map[string]nameOwner, len(siblings))
	for _, sibling := range siblings {
		norm := driver.NormalizeName(sibling.Name)
		if cur, ok := nameOwners[norm]; !ok {
			nameOwners[norm] = nameOwner{id: sibling.ID}
		} else if cur.id != sibling.ID {
			cur.multiple = true
			nameOwners[norm] = cur
		}
	}

	results := make([]PreviewItem, len(files))
	allValid := true
	for i, item := range files {
		newName := candidates[i]
		normTarget := normalizedTargets[i]
		changed := item.Name != newName

		var errMsg *string
		var details map[string]any
		if issue := driver.ValidateTargetName(item, newName); issue != nil {
			errMsg = new(issue.Message)
			details = issue.Details()
		}

		canRenameFalse := item.CanRename != nil && !*item.CanRename
		if canRenameFalse && changed {
			errMsg = new("This item cannot be renamed with the current permissions")
			details = map[string]any{
				"reason": "ITEM_RENAME_UNAVAILABLE",
				"params": map[string]any{},
			}
		}

		// Pre-existing duplicate names may remain unchanged; only changed targets create conflicts.
		owner, occupied := nameOwners[normTarget]
		otherOwned := occupied && (owner.multiple || owner.id != item.ID)
		conflict := changed && (targetCounts[normTarget] > 1 || otherOwned)
		if conflict && errMsg == nil {
			errMsg = new("目标名称出现重复")
		}

		valid := errMsg == nil && !conflict
		if !valid {
			allValid = false
		}
		results[i] = PreviewItem{
			FileID:       item.ID,
			OriginalName: item.Name,
			NewName:      newName,
			Changed:      changed,
			Valid:        valid,
			Conflict:     conflict,
			Error:        errMsg,
			Details:      details,
		}
	}
	s.logPhase(req.StorageID, "validation", len(files), valStart)

	return results, files, allValid, nil
}

func (s *PreviewService) logPhase(storageID, phase string, itemCount int, started time.Time) {
	s.log(
		slog.LevelDebug,
		"Preview phase finished phase=%s item_count=%d duration_ms=%.2f storage_id=%s",
		phase, itemCount, elapsedMS(started), storageID,
	)
}

func duplicateStrings(values []string) []string {
	counts := make(map[string]int, len(values))
	for _, v := range values {
		counts[v]++
	}
	var duplicates []string
	for _, v := range values {
		if counts[v] > 1 {
			duplicates = append(duplicates, v)
			counts[v] = 0
		}
	}
	return duplicates
}

func previewConnectionChangedError() error {
	return &fault.Error{
		Code:    fault.StorageChanged,
		Message: "Storage changed while creating the preview",
	}
}

func elapsedMS(started time.Time) float64 {
	return float64(time.Since(started)) / float64(time.Millisecond)
}
