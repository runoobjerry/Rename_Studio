package rename

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const defaultProgressTTL = 10 * time.Minute

// ExecuteOptions configures optional ExecuteService collaborators and timeouts.
type ExecuteOptions struct {
	Logger       *logging.Logger
	Now          func() time.Time
	ProgressTTL  *time.Duration
	WriteTimeout *time.Duration
}

type progressEntry struct {
	active    bool
	expiresAt time.Time
	state     Progress
}

// ExecuteService orchestrates pre-write revalidation, preview consumption,
// per-file write dispatch, unknown write recovery,
// progress tracking, and cache reconciliation.
type ExecuteService struct {
	manager        StorageManager
	directories    DirectoryService
	previews       *PreviewStore
	previewService *PreviewService
	logger         *logging.Logger
	nowFn          func() time.Time
	progressTTL    time.Duration
	writeTimeout   time.Duration

	writes *scheduler.Scheduler

	progressMu sync.Mutex
	progress   map[string]progressEntry
}

// NewExecuteService constructs an ExecuteService.
func NewExecuteService(
	manager StorageManager,
	directories DirectoryService,
	previews *PreviewStore,
	previewService *PreviewService,
	writes *scheduler.Scheduler,
	opts ExecuteOptions,
) *ExecuteService {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	progressTTL := defaultProgressTTL
	if opts.ProgressTTL != nil {
		progressTTL = *opts.ProgressTTL
	}
	writeTimeout := defaultWriteTimeout
	if opts.WriteTimeout != nil && *opts.WriteTimeout > 0 {
		writeTimeout = *opts.WriteTimeout
	}
	return &ExecuteService{
		manager:        manager,
		directories:    directories,
		previews:       previews,
		previewService: previewService,
		logger:         opts.Logger,
		nowFn:          nowFn,
		progressTTL:    progressTTL,
		writeTimeout:   writeTimeout,
		writes:         writes,
		progress:       make(map[string]progressEntry),
	}
}

func (s *ExecuteService) log(level slog.Level, format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(level, "Rename", format, args...)
	}
}

// Wait blocks until all in-flight batch executions have finished draining and
// released their guards, or until ctx expires.
func (s *ExecuteService) Wait(ctx context.Context) error {
	return s.writes.Wait(ctx)
}

// Progress returns an independent copy of the current progress for previewID,
// falling back to a "waiting" progress snapshot while an unexecuted preview is active.
func (s *ExecuteService) Progress(previewID string) (Progress, error) {
	s.progressMu.Lock()
	s.purgeProgressLocked(s.nowFn())
	if entry, ok := s.progress[previewID]; ok {
		copyVal := cloneProgress(entry.state)
		s.progressMu.Unlock()
		return copyVal, nil
	}
	s.progressMu.Unlock()

	snapshot, err := s.previews.Get(previewID)
	if err != nil {
		return Progress{}, err
	}
	return Progress{
		PreviewID: previewID,
		Total:     countChanged(snapshot.Response.Items),
		Processed: 0,
		Phase:     PhaseWaiting,
	}, nil
}

func (s *ExecuteService) purgeProgressLocked(now time.Time) {
	for id, entry := range s.progress {
		if !entry.active && !entry.expiresAt.After(now) {
			delete(s.progress, id)
		}
	}
}

func (s *ExecuteService) setProgressActive(previewID string, total int) {
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	s.purgeProgressLocked(s.nowFn())
	s.progress[previewID] = progressEntry{
		active: true,
		state: Progress{
			PreviewID: previewID,
			Total:     total,
			Processed: 0,
			Phase:     PhaseValidating,
		},
	}
}

func (s *ExecuteService) updateProgress(previewID string, mutate func(p *Progress)) {
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	if entry, ok := s.progress[previewID]; ok {
		mutate(&entry.state)
		s.progress[previewID] = entry
	}
}

func (s *ExecuteService) finishProgress(previewID string, phase Phase, errMsg *string, setProcessedToTotal bool) {
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	entry, ok := s.progress[previewID]
	if !ok {
		return
	}
	entry.active = false
	entry.expiresAt = s.nowFn().Add(s.progressTTL)
	entry.state.Phase = phase
	entry.state.Error = storage.ClonePtr(errMsg)
	if setProcessedToTotal {
		entry.state.Processed = entry.state.Total
	}
	s.progress[previewID] = entry
}

type executeResult struct {
	resp ExecuteResponse
	err  error
}

// Execute starts the batch rename task detached from caller cancellation so closing
// the frontend page does not interrupt an accepted rename, while returning ctx.Err()
// promptly if the caller disconnects.
func (s *ExecuteService) Execute(ctx context.Context, previewID string) (ExecuteResponse, error) {
	accepted, finish, err := s.writes.Accept(ctx)
	if err != nil {
		return ExecuteResponse{}, writeNotStarted(err)
	}
	done := make(chan executeResult, 1)
	go func() {
		defer finish()
		resp, err := s.run(accepted, previewID)
		done <- executeResult{resp: resp, err: err}
	}()
	select {
	case res := <-done:
		return res.resp, res.err
	case <-ctx.Done():
		return ExecuteResponse{}, ctx.Err()
	}
}

func (s *ExecuteService) run(ctx context.Context, previewID string) (ExecuteResponse, error) {
	snapshot, err := s.previews.Get(previewID)
	if err != nil {
		return ExecuteResponse{}, err
	}
	storageID := snapshot.Request.StorageID
	guard, err := s.manager.AcquireExecutionContext(ctx, storageID, snapshot.ConnectionRevision)
	if err != nil {
		if dispatchInterrupted(err) {
			return ExecuteResponse{}, writeNotStarted(err)
		}
		return ExecuteResponse{}, err
	}
	defer guard.Release()
	snapshot, err = s.previews.Get(previewID)
	if err != nil {
		return ExecuteResponse{}, err
	}
	if err := guard.ReserveRename("", snapshot.Sources); err != nil {
		return ExecuteResponse{}, err
	}

	started := time.Now()
	total := countChanged(snapshot.Response.Items)
	s.setProgressActive(previewID, total)
	s.log(slog.LevelInfo, "Batch rename started item_count=%d storage_id=%s operation_id=%s", total, storageID, previewID)

	var execErr error
	finished := false
	defer func() {
		if finished {
			return
		}
		msg := progressErrorMessage(execErr)
		s.finishProgress(previewID, PhaseFailed, &msg, false)
	}()

	s.log(slog.LevelDebug, "Batch rename revalidation started storage_id=%s operation_id=%s", storageID, previewID)
	sources, err := s.revalidate(ctx, snapshot)
	if err != nil {
		// Revalidation only reads state; mark explicitly that no write started.
		if dispatchInterrupted(err) {
			execErr = writeNotStarted(err)
		} else {
			execErr = cloneFaultWithExecutionNotStarted(err)
		}
		return ExecuteResponse{}, execErr
	}
	s.log(slog.LevelDebug, "Batch rename revalidation completed item_count=%d storage_id=%s operation_id=%s", len(sources), storageID, previewID)

	resp, err := s.executeSnapshot(ctx, snapshot, sources, guard)
	if err != nil {
		execErr = err
		return ExecuteResponse{}, err
	}

	s.finishProgress(previewID, PhaseFinished, nil, true)
	finished = true

	errorCodeSet := make(map[string]struct{})
	for _, item := range resp.Items {
		if item.ErrorCode != nil {
			errorCodeSet[string(*item.ErrorCode)] = struct{}{}
		}
	}
	errorCodes := make([]string, 0, len(errorCodeSet))
	for code := range errorCodeSet {
		errorCodes = append(errorCodes, code)
	}
	slices.Sort(errorCodes)
	codeSummary := "none"
	if len(errorCodes) > 0 {
		codeSummary = strings.Join(errorCodes, ",")
	}
	level := slog.LevelInfo
	if resp.Status == ExecutionIncomplete {
		level = slog.LevelWarn
	}
	s.log(
		level,
		"Batch rename completed succeeded=%d failed=%d unknown=%d skipped=%d error_codes=%s duration_ms=%.2f storage_id=%s operation_id=%s",
		resp.Counts.Renamed, resp.Counts.Failed, resp.Counts.Unknown, resp.Counts.Skipped,
		codeSummary, elapsedMS(started), storageID, previewID,
	)
	return resp, nil
}

func (s *ExecuteService) revalidate(ctx context.Context, snapshot PreviewSnapshot) ([]storage.FileItem, error) {
	if !snapshot.Response.Valid {
		return nil, &fault.Error{
			Code:    fault.Validation,
			Message: "Rename preview contains invalid items",
		}
	}
	if len(snapshot.Sources) == 0 {
		return nil, &fault.Error{
			Code:    fault.PreviewExpired,
			Message: "Files changed after the preview was created",
		}
	}

	storageID := snapshot.Request.StorageID
	parent := snapshot.Sources[0].ParentDirectory()

	listing, err := s.directories.ListDirectory(ctx, storageID, parent, directory.ListOptions{
		Mode: directory.ModeVerify,
	})
	if err != nil {
		var fe *fault.Error
		if asFault(err, &fe) && fe.Code == fault.NotFound {
			s.invalidateParent(storageID, parent)
			return nil, &fault.Error{
				Code:    fault.PreviewExpired,
				Message: "Files changed after the preview was created",
				Cause:   err,
			}
		}
		return nil, err
	}

	byID := make(map[string]storage.FileItem, len(listing.Items))
	for _, item := range listing.Items {
		byID[item.ID] = item
	}
	sources := make([]storage.FileItem, 0, len(snapshot.Request.FileIDs))
	for i, fileID := range snapshot.Request.FileIDs {
		src, ok := byID[fileID]
		if !ok || src.RenameResource != snapshot.Sources[i].RenameResource || src.RenameParent != snapshot.Sources[i].RenameParent {
			s.invalidateParent(storageID, parent)
			return nil, &fault.Error{
				Code:    fault.PreviewExpired,
				Message: "Files changed after the preview was created",
			}
		}
		sources = append(sources, src)
	}

	items, _, _, err := s.previewService.Evaluate(ctx, snapshot.Request, EvaluateOptions{
		Files:    sources,
		Siblings: listing.Items,
	})
	if err != nil {
		return nil, err
	}

	if !equalPreviewItems(items, snapshot.Response.Items) {
		s.invalidateParent(storageID, parent)
		return nil, &fault.Error{
			Code:    fault.PreviewExpired,
			Message: "Rename preview is no longer valid",
		}
	}
	return sources, nil
}

func (s *ExecuteService) invalidateParent(storageID string, parent storage.Location) {
	scope := directory.NewRenameCacheScope()
	scope.MarkStaleParent(parent)
	s.directories.InvalidateRename(storageID, scope)
}

func (s *ExecuteService) executeSnapshot(
	ctx context.Context,
	snapshot PreviewSnapshot,
	sources []storage.FileItem,
	guard *storage.ExecutionGuard,
) (ExecuteResponse, error) {
	items := make([]ExecuteItem, len(snapshot.Response.Items))
	indexByID := make(map[string]int, len(snapshot.Response.Items))
	var changed []PreviewItem
	for i, item := range snapshot.Response.Items {
		indexByID[item.FileID] = i
		execItem := ExecuteItem{
			FileID:       item.FileID,
			OriginalName: item.OriginalName,
			NewName:      item.NewName,
			Status:       StatusFailed,
		}
		if !item.Changed {
			execItem.Status = StatusSkipped
			orig := item.OriginalName
			execItem.ActualName = &orig
		} else {
			changed = append(changed, item)
		}
		items[i] = execItem
	}

	if len(changed) == 0 {
		s.previews.Consume(snapshot.PreviewID)
		return buildExecuteResponse(snapshot.PreviewID, items), nil
	}

	lease, err := s.manager.AcquireDriver(snapshot.Request.StorageID)
	if err != nil {
		return ExecuteResponse{}, err
	}
	defer lease.Release()
	driver := lease.Driver()

	if resolver, ok := driver.(storage.RenameParentResolver); ok {
		parent := snapshot.Sources[0].ParentDirectory()
		path, err := resolver.ResolveRenameParent(ctx, parent, sources[0].RenameParent.ID)
		if err != nil {
			if dispatchInterrupted(err) {
				return ExecuteResponse{}, writeNotStarted(err)
			}
			return ExecuteResponse{}, cloneFaultWithExecutionNotStarted(err)
		}
		for i := range sources {
			sources[i].ParentPath = path
			sources[i].ParentLocation = &parent
		}
	}
	s.previews.Consume(snapshot.PreviewID)

	byID := make(map[string]storage.FileItem, len(sources))
	for _, src := range sources {
		byID[src.ID] = src
	}

	requests := make([]storage.RenameRequest, len(changed))
	sourceParents := make(map[string]storage.Location, len(changed))
	for i, item := range changed {
		requests[i] = storage.RenameRequest{
			FileID:  item.FileID,
			NewName: item.NewName,
		}
		sourceParents[item.FileID] = byID[item.FileID].ParentDirectory()
	}

	var folderIDs []string
	for _, src := range snapshot.Sources {
		if src.IsDirectory {
			if _, ok := sourceParents[src.ID]; ok {
				folderIDs = append(folderIDs, src.ID)
			}
		}
	}
	scope := directory.NewRenameCacheScope(folderIDs...)

	observe := func(fileID string, file *storage.FileItem, outcomeErr *fault.Error, targetConfirmed bool) {
		parent := sourceParents[fileID]
		if outcomeErr != nil {
			scope.ObserveError(fileID, parent, outcomeErr)
			return
		}
		if file != nil {
			scope.ObserveFile(fileID, parent, byID[fileID].Name, file.ToRenameFile(), targetConfirmed)
		}
	}

	recordProgress := func(count int) {
		s.updateProgress(snapshot.PreviewID, func(p *Progress) {
			p.Processed += count
		})
	}

	s.updateProgress(snapshot.PreviewID, func(p *Progress) {
		p.Phase = PhaseRenaming
	})

	guard.InvalidateAliasCaches()
	defer guard.InvalidateAliasCaches()
	writeErr := s.directories.WithWrite(snapshot.Request.StorageID, snapshot.ConnectionRevision, scope, func() error {
		return s.writeItems(ctx, driver, snapshot, requests, byID, items, indexByID, recordProgress, observe)
	})
	if writeErr != nil {
		return ExecuteResponse{}, writeErr
	}
	return buildExecuteResponse(snapshot.PreviewID, items), nil
}

func (s *ExecuteService) writeItems(
	ctx context.Context,
	driver storage.Driver,
	snapshot PreviewSnapshot,
	requests []storage.RenameRequest,
	sources map[string]storage.FileItem,
	items []ExecuteItem,
	indexByID map[string]int,
	onProcessed func(int),
	observe func(string, *storage.FileItem, *fault.Error, bool),
) error {
	dispatch, cancel := context.WithTimeout(ctx, s.writeTimeout)
	defer cancel()
	op := s.writes.Operation(dispatch, driver.ProviderType(), scheduler.Connection{
		ID: snapshot.Request.StorageID, Revision: snapshot.ConnectionRevision,
	})
	defer op.Stop()

	results := make([]itemWriteResult[storage.FileItem], len(requests))
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(op.Parallelism(), len(requests)) {
		workers.Go(func() {
			for !op.Done() {
				i := int(next.Add(1)) - 1
				if i >= len(requests) {
					return
				}
				req := requests[i]
				outcome := runItemWrite(op, req, func(ctx context.Context) (storage.FileItem, error) {
					return driver.RenameItem(ctx, sources[req.FileID], req.NewName)
				}, driver.GetMetadata, func(file storage.FileItem) string { return file.Name }, observe, s.logger)
				results[i] = outcome
				if outcome.err != nil {
					if !dispatchInterrupted(outcome.err) {
						op.Stop()
					}
					return
				}
				onProcessed(1)
			}
		})
	}
	workers.Wait()

	attempted, unprocessed, unknown := false, false, false
	var unexpected error
	for _, result := range results {
		attempted = attempted || result.attempted
		unknown = unknown || isUnknownFault(result.fault)
		unprocessed = unprocessed || (result.file == nil && result.fault == nil)
		if result.err != nil && !dispatchInterrupted(result.err) && unexpected == nil {
			unexpected = result.err
		}
	}
	if !attempted && unprocessed {
		if unexpected != nil {
			return unexpected
		}
		return writeNotStarted(dispatch.Err())
	}

	stopReason := writeStopped
	switch {
	case unknown:
		stopReason = string(fault.RenameOutcomeUnknown)
	case errors.Is(dispatch.Err(), context.DeadlineExceeded):
		stopReason = writeDeadline
	case unexpected != nil:
		stopReason = string(fault.Internal)
	}
	if unexpected != nil {
		s.log(slog.LevelError, "Rename dispatch interrupted storage_id=%s operation_id=%s",
			snapshot.Request.StorageID, snapshot.PreviewID)
	}
	for i, req := range requests {
		item := &items[indexByID[req.FileID]]
		result := results[i]
		switch {
		case result.fault != nil:
			recordExecuteFailure(item, result.fault)
		case result.file != nil:
			recordExecuteSuccess(item, *result.file)
		default:
			recordExecuteFailure(item, notAttemptedError(stopReason))
		}
	}
	return nil
}

func recordExecuteFailure(item *ExecuteItem, fe *fault.Error) {
	item.Status = failureStatus(fe)
	msg := fe.Message
	code := fe.Code
	item.Error = &msg
	item.ErrorCode = &code
	item.Details = nonEmptyDetails(fe.Details)
	item.ActualName = extractActualName(fe.Details)
	item.CurrentFile = nil
}

func recordExecuteSuccess(item *ExecuteItem, current storage.FileItem) {
	item.Status = StatusRenamed
	item.Error = nil
	item.ErrorCode = nil
	item.Details = nil
	newName := item.NewName
	item.ActualName = &newName
	fileCopy := storage.CloneFileItem(current)
	item.CurrentFile = &fileCopy
}

func buildExecuteResponse(previewID string, items []ExecuteItem) ExecuteResponse {
	incomplete := false
	for _, item := range items {
		// A skipped write still makes a batch incomplete when it carries the stop error.
		if item.ErrorCode != nil {
			incomplete = true
			break
		}
	}
	status := ExecutionCompleted
	if incomplete {
		status = ExecutionIncomplete
	}
	return ExecuteResponse{
		PreviewID: previewID,
		Status:    status,
		Counts:    countsFromExecuteItems(items),
		Items:     items,
	}
}

func progressErrorMessage(err error) string {
	var fe *fault.Error
	if asFault(err, &fe) && fe.Message != "" {
		return fe.Message
	}
	return "Rename execution interrupted"
}
