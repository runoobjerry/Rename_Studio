package rename

import (
	"context"
	"log/slog"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// SingleOptions configures optional SingleRenameService collaborators and timeouts.
type SingleOptions struct {
	Logger       *logging.Logger
	WriteTimeout *time.Duration
}

// SingleRenameService executes direct single-item renames by file ID without
// requiring or consuming a preview, while sharing connection occupancy and
// directory cache reconciliation with batch execution.
type SingleRenameService struct {
	manager      StorageManager
	directories  DirectoryService
	logger       *logging.Logger
	writeTimeout time.Duration
	writes       *scheduler.Scheduler
}

// NewSingleRenameService constructs a SingleRenameService.
func NewSingleRenameService(
	manager StorageManager,
	directories DirectoryService,
	writes *scheduler.Scheduler,
	opts SingleOptions,
) *SingleRenameService {
	writeTimeout := defaultWriteTimeout
	if opts.WriteTimeout != nil && *opts.WriteTimeout > 0 {
		writeTimeout = *opts.WriteTimeout
	}
	return &SingleRenameService{
		manager:      manager,
		directories:  directories,
		logger:       opts.Logger,
		writeTimeout: writeTimeout,
		writes:       writes,
	}
}

func (s *SingleRenameService) log(level slog.Level, format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(level, "Rename", format, args...)
	}
}

// Wait blocks until all in-flight single renames have finished draining and
// released their guards, or until ctx expires.
func (s *SingleRenameService) Wait(ctx context.Context) error {
	return s.writes.Wait(ctx)
}

type singleResult struct {
	resp SingleExecuteResponse
	err  error
}

// Execute starts a direct single-item rename detached from caller cancellation so
// closing the frontend page does not prevent completion or cache reconciliation,
// while returning ctx.Err() promptly if the caller disconnects.
func (s *SingleRenameService) Execute(
	ctx context.Context,
	storageID string,
	req SingleExecuteRequest,
) (SingleExecuteResponse, error) {
	accepted, finish, err := s.writes.Accept(ctx)
	if err != nil {
		return SingleExecuteResponse{}, writeNotStarted(err)
	}
	done := make(chan singleResult, 1)
	go func() {
		defer finish()
		resp, err := s.run(accepted, storageID, req)
		done <- singleResult{resp: resp, err: err}
	}()
	select {
	case res := <-done:
		return res.resp, res.err
	case <-ctx.Done():
		return SingleExecuteResponse{}, ctx.Err()
	}
}

func (s *SingleRenameService) run(
	ctx context.Context,
	storageID string,
	req SingleExecuteRequest,
) (SingleExecuteResponse, error) {
	// StorageManager guards both batch execution and connection mutations.
	guard, err := s.manager.AcquireExecutionContext(ctx, storageID, req.Revision)
	if err != nil {
		if dispatchInterrupted(err) {
			return SingleExecuteResponse{}, writeNotStarted(err)
		}
		return SingleExecuteResponse{}, err
	}
	defer guard.Release()
	if err := guard.ReserveRename(req.FileID, nil); err != nil {
		return SingleExecuteResponse{}, err
	}

	def, err := s.manager.ProviderDefinition(storageID)
	if err != nil {
		return SingleExecuteResponse{}, err
	}
	if !def.Info.CanRename {
		return SingleExecuteResponse{}, &fault.Error{
			Code:    fault.Validation,
			Message: "This storage does not support renaming",
		}
	}

	lease, err := s.manager.AcquireDriver(storageID)
	if err != nil {
		return SingleExecuteResponse{}, err
	}
	defer lease.Release()
	driver := lease.Driver()

	started := time.Now()
	s.log(
		slog.LevelInfo,
		"Single rename started provider=%s storage_id=%s operation_id=%s",
		driver.ProviderType(), storageID, req.OperationID,
	)

	// Pre-seed folder_ids with req.FileID because direct rename does not read
	// metadata beforehand; ObserveError discards it on explicit rejection.
	scope := directory.NewRenameCacheScope(req.FileID)
	observe := func(fileID string, file *storage.RenameFile, outcomeErr *fault.Error, targetConfirmed bool) {
		if outcomeErr != nil {
			scope.ObserveError(fileID, req.Location, outcomeErr)
			return
		}
		if file != nil {
			scope.ObserveFile(fileID, req.Location, req.OriginalName, *file, targetConfirmed)
		}
	}

	guard.InvalidateAliasCaches()
	defer guard.InvalidateAliasCaches()
	var outcome itemWriteResult[storage.RenameFile]
	writeErr := s.directories.WithWrite(storageID, req.Revision, scope, func() error {
		writeCtx, cancelWrite := context.WithTimeout(ctx, s.writeTimeout)
		defer cancelWrite()
		op := s.writes.Operation(writeCtx, driver.ProviderType(), scheduler.Connection{
			ID: storageID, Revision: req.Revision,
		})
		defer op.Stop()
		outcome = runItemWrite(op, storage.RenameRequest{
			FileID: req.FileID, NewName: req.TargetName,
		}, func(ctx context.Context) (storage.RenameFile, error) {
			return driver.RenameSingle(ctx, req.FileID, req.TargetName)
		}, driver.GetSingleMetadata, func(file storage.RenameFile) string { return file.Name }, observe, s.logger)
		if dispatchInterrupted(outcome.err) {
			return writeNotStarted(outcome.err)
		}
		return outcome.err
	})
	if writeErr != nil {
		return SingleExecuteResponse{}, writeErr
	}

	item := SingleExecuteItem{
		FileID:       req.FileID,
		OriginalName: req.OriginalName,
		NewName:      req.TargetName,
		Status:       StatusFailed,
	}
	var execStatus ExecutionStatus
	if outcome.fault != nil {
		fe := outcome.fault
		item.Status = failureStatus(fe)
		msg := fe.Message
		code := fe.Code
		item.Error = &msg
		item.ErrorCode = &code
		item.Details = nonEmptyDetails(fe.Details)
		item.ActualName = extractActualName(fe.Details)
		execStatus = ExecutionIncomplete
		s.log(
			slog.LevelWarn,
			"Single rename incomplete status=%s error_code=%s duration_ms=%.2f storage_id=%s operation_id=%s",
			item.Status, code, elapsedMS(started), storageID, req.OperationID,
		)
	} else {
		fileCopy := storage.CloneRenameFile(*outcome.file)
		actual := fileCopy.Name
		item.Status = StatusRenamed
		item.CurrentFile = &fileCopy
		item.ActualName = &actual
		execStatus = ExecutionCompleted
		s.log(
			slog.LevelInfo,
			"Single rename completed duration_ms=%.2f storage_id=%s operation_id=%s",
			elapsedMS(started), storageID, req.OperationID,
		)
	}

	items := []SingleExecuteItem{item}
	return SingleExecuteResponse{
		OperationID: req.OperationID,
		Status:      execStatus,
		Counts:      countsFromSingleItems(items),
		Items:       items,
	}, nil
}
