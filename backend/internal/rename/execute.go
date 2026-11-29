package rename

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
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
// serialized batch execution, concurrent group dispatch, unknown write recovery,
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

	// Process-wide batch serialization lock implemented as a 1-slot channel so
	// waiting callers can exit promptly if their request context is cancelled.
	batchSem chan struct{}

	progressMu sync.Mutex
	progress   map[string]progressEntry

	activeWG sync.WaitGroup
}

// NewExecuteService constructs an ExecuteService.
func NewExecuteService(
	manager StorageManager,
	directories DirectoryService,
	previews *PreviewStore,
	previewService *PreviewService,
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
		batchSem:       make(chan struct{}, 1),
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
	done := make(chan struct{})
	go func() {
		s.activeWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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

// Execute revalidates the stored preview snapshot against live directory contents,
// consumes the preview, dispatches renames respecting provider batch and concurrency
// limits, reconciles unknown writes, coordinates directory cache updates, and returns
// per-item results in requested order.
func (s *ExecuteService) Execute(ctx context.Context, previewID string) (ExecuteResponse, error) {
	// Serialize batch executions within the process so two batches cannot contend
	// for target filenames in the same directory.
	select {
	case s.batchSem <- struct{}{}:
	case <-ctx.Done():
		return ExecuteResponse{}, ctx.Err()
	}
	defer func() { <-s.batchSem }()

	s.activeWG.Add(1)
	defer s.activeWG.Done()

	snapshot, err := s.previews.Get(previewID)
	if err != nil {
		return ExecuteResponse{}, err
	}
	storageID := snapshot.Request.StorageID
	guard, err := s.manager.AcquireExecution(storageID, snapshot.ConnectionRevision)
	if err != nil {
		return ExecuteResponse{}, err
	}
	defer guard.Release()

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
		execErr = cloneFaultWithExecutionNotStarted(err)
		return ExecuteResponse{}, execErr
	}
	s.log(slog.LevelDebug, "Batch rename revalidation completed item_count=%d storage_id=%s operation_id=%s", len(sources), storageID, previewID)

	s.previews.Consume(previewID)

	resp, err := s.executeSnapshot(ctx, snapshot, sources)
	if err != nil {
		execErr = err
		if ctx.Err() != nil {
			s.log(slog.LevelWarn, "Batch rename was cancelled storage_id=%s operation_id=%s", storageID, previewID)
		}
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
	for _, fileID := range snapshot.Request.FileIDs {
		src, ok := byID[fileID]
		if !ok {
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
		return buildExecuteResponse(snapshot.PreviewID, items), nil
	}

	lease, err := s.manager.AcquireDriver(snapshot.Request.StorageID)
	if err != nil {
		return ExecuteResponse{}, err
	}
	defer lease.Release()
	driver := lease.Driver()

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

	var outcomes map[string]batchOutcome
	writeErr := s.directories.WithWrite(snapshot.Request.StorageID, snapshot.ConnectionRevision, scope, func() error {
		var batchErr error
		outcomes, batchErr = s.renameInBatches(ctx, driver, requests, recordProgress, observe)
		return batchErr
	})
	if writeErr != nil {
		return ExecuteResponse{}, writeErr
	}

	for _, item := range changed {
		idx := indexByID[item.FileID]
		out := outcomes[item.FileID]
		if out.err != nil {
			recordExecuteFailure(&items[idx], out.err)
		} else {
			recordExecuteSuccess(&items[idx], *out.file)
		}
	}

	return buildExecuteResponse(snapshot.PreviewID, items), nil
}

type batchOutcome struct {
	file *storage.FileItem
	err  *fault.Error
}

type batchResult struct {
	groupIndex    int
	count         int
	outcomes      map[string]batchOutcome
	unexpectedErr error
}

func (s *ExecuteService) renameInBatches(
	ctx context.Context,
	driver storage.Driver,
	requests []storage.RenameRequest,
	onProcessed func(int),
	observe func(fileID string, file *storage.FileItem, err *fault.Error, targetConfirmed bool),
) (map[string]batchOutcome, error) {
	limits := driver.ExecutionLimits()
	batchSize := limits.BatchSize
	if batchSize <= 0 {
		batchSize = 1
	}
	concurrency := limits.Concurrency
	if concurrency <= 0 {
		concurrency = 1
	}
	requestCount := len(requests)
	if concurrency >= 2 && batchSize < requestCount && requestCount <= 2*batchSize {
		batchSize = (requestCount + 1) / 2
	}

	// Committed writes run on a detached, bounded context so caller cancellation
	// stops dispatching new groups while letting started groups finish safely.
	writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), s.writeTimeout)
	defer cancelWrite()

	outcomes := make(map[string]batchOutcome, requestCount)
	doneCh := make(chan batchResult, concurrency)

	var schedMu sync.Mutex
	reconciling := make(map[int]struct{})
	hasReconciling := func() bool {
		schedMu.Lock()
		defer schedMu.Unlock()
		return len(reconciling) > 0
	}
	markReconciling := func(groupIndex int) {
		schedMu.Lock()
		reconciling[groupIndex] = struct{}{}
		schedMu.Unlock()
	}
	clearReconciling := func(groupIndex int) {
		schedMu.Lock()
		delete(reconciling, groupIndex)
		schedMu.Unlock()
	}

	offset := 0
	inFlight := 0
	stopped := false

	startBatches := func() {
		for !stopped && !hasReconciling() && inFlight < concurrency && offset < requestCount && ctx.Err() == nil {
			end := min(offset+batchSize, requestCount)
			batch := requests[offset:end]
			groupIndex := offset/batchSize + 1
			offset = end
			inFlight++

			s.log(
				slog.LevelDebug,
				"Rename group started provider=%s group=%d item_count=%d in_flight=%d",
				driver.ProviderType(), groupIndex, len(batch), inFlight,
			)

			go func(idx int, reqs []storage.RenameRequest) {
				started := time.Now()
				var onUnknown func()
				if concurrency >= 2 {
					onUnknown = func() { markReconciling(idx) }
				}
				batchOutcomes, unexpectedErr := s.safeRenameMany(writeCtx, driver, reqs, onUnknown, observe)
				s.log(
					slog.LevelDebug,
					"Rename group finished provider=%s group=%d item_count=%d duration_ms=%.2f",
					driver.ProviderType(), idx, len(reqs), elapsedMS(started),
				)
				doneCh <- batchResult{
					groupIndex:    idx,
					count:         len(reqs),
					outcomes:      batchOutcomes,
					unexpectedErr: unexpectedErr,
				}
			}(groupIndex, batch)
		}
	}

	drainRemaining := func() {
		for inFlight > 0 {
			res := <-doneCh
			inFlight--
			clearReconciling(res.groupIndex)
		}
	}

	startBatches()
	if inFlight == 0 && offset < requestCount && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	for inFlight > 0 {
		select {
		case first := <-doneCh:
			completed := []batchResult{first}
		drainReady:
			for len(completed) < inFlight {
				select {
				case next := <-doneCh:
					completed = append(completed, next)
				default:
					break drainReady
				}
			}
			// Collect every group completed in this turn in group-index order before refilling.
			slices.SortFunc(completed, func(a, b batchResult) int {
				return cmp.Compare(a.groupIndex, b.groupIndex)
			})

			var unexpectedErr error
			for _, res := range completed {
				inFlight--
				clearReconciling(res.groupIndex)
				if res.unexpectedErr != nil {
					if unexpectedErr == nil {
						unexpectedErr = res.unexpectedErr
					}
					continue
				}
				if unexpectedErr != nil {
					continue
				}
				for fileID, out := range res.outcomes {
					outcomes[fileID] = out
					if isUnknownFault(out.err) {
						stopped = true
					}
				}
				if onProcessed != nil {
					onProcessed(res.count)
				}
			}
			if unexpectedErr != nil {
				drainRemaining()
				return nil, unexpectedErr
			}
			if ctx.Err() != nil {
				if inFlight > 0 || offset < requestCount {
					drainRemaining()
					return nil, ctx.Err()
				}
				break
			}
			startBatches()

		case <-ctx.Done():
			drainRemaining()
			return nil, ctx.Err()
		}
	}

	for _, req := range requests[offset:] {
		outcomes[req.FileID] = batchOutcome{err: notAttemptedError()}
	}
	return outcomes, nil
}

func (s *ExecuteService) safeRenameMany(
	ctx context.Context,
	driver storage.Driver,
	reqs []storage.RenameRequest,
	onUnknown func(),
	observe func(fileID string, file *storage.FileItem, err *fault.Error, targetConfirmed bool),
) (outcomes map[string]batchOutcome, unexpectedErr error) {
	defer func() {
		if r := recover(); r != nil {
			outcomes = nil
			unexpectedErr = fmt.Errorf("rename batch panicked: %v", r)
		}
	}()

	raw := driver.RenameMany(ctx, reqs)
	outcomes = make(map[string]batchOutcome, len(reqs))
	hasUnknown := false

	for _, req := range reqs {
		out, ok := raw[req.FileID]
		var bo batchOutcome
		if !ok || (out.File == nil && out.Err == nil) {
			bo = batchOutcome{
				err: &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: "Rename batch did not return an outcome for this item",
				},
			}
		} else if out.Err != nil {
			var fe *fault.Error
			if !asFault(out.Err, &fe) {
				return nil, out.Err
			}
			bo = batchOutcome{err: fe}
		} else {
			bo = batchOutcome{file: out.File}
		}
		if isUnknownFault(bo.err) {
			hasUnknown = true
		}
		outcomes[req.FileID] = bo
	}

	if hasUnknown && onUnknown != nil {
		// Pause dispatching new groups BEFORE starting metadata verification reads.
		onUnknown()
	}

	for _, req := range reqs {
		cur := outcomes[req.FileID]
		resolvedFile, resolvedErr := resolveOutcome(
			ctx,
			driver.GetMetadata,
			func(f storage.FileItem) string { return f.Name },
			req,
			cur.file,
			cur.err,
			observe,
			false,
			s.logger,
		)
		outcomes[req.FileID] = batchOutcome{
			file: resolvedFile,
			err:  resolvedErr,
		}
	}
	return outcomes, nil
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
