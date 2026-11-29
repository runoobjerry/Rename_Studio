package rename

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/directory"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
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
	activeWG     sync.WaitGroup
}

// NewSingleRenameService constructs a SingleRenameService.
func NewSingleRenameService(
	manager StorageManager,
	directories DirectoryService,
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

type singleOutcome struct {
	file          *storage.RenameFile
	err           *fault.Error
	unexpectedErr error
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
	done := make(chan singleResult, 1)
	s.activeWG.Add(1)
	go func() {
		defer s.activeWG.Done()
		resp, err := s.run(context.WithoutCancel(ctx), storageID, req)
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
	guard, err := s.manager.AcquireExecution(storageID, req.Revision)
	if err != nil {
		return SingleExecuteResponse{}, err
	}
	defer guard.Release()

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

	var outcome singleOutcome
	writeErr := s.directories.WithWrite(storageID, req.Revision, scope, func() error {
		writeCtx, cancelWrite := context.WithTimeout(ctx, s.writeTimeout)
		defer cancelWrite()

		outcome = s.runSingleWrite(writeCtx, driver, storage.RenameRequest{
			FileID:  req.FileID,
			NewName: req.TargetName,
		}, observe)
		if outcome.unexpectedErr != nil {
			return outcome.unexpectedErr
		}
		return nil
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
	if outcome.err != nil {
		fe := outcome.err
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

func (s *SingleRenameService) runSingleWrite(
	ctx context.Context,
	driver storage.Driver,
	req storage.RenameRequest,
	observe func(fileID string, file *storage.RenameFile, err *fault.Error, targetConfirmed bool),
) (res singleOutcome) {
	defer func() {
		if r := recover(); r != nil {
			res = singleOutcome{unexpectedErr: fmt.Errorf("single rename panicked: %v", r)}
		}
	}()

	var filePtr *storage.RenameFile
	var fe *fault.Error
	renamed, err := driver.RenameSingle(ctx, req.FileID, req.NewName)
	if err != nil {
		if !asFault(err, &fe) {
			return singleOutcome{unexpectedErr: err}
		}
	} else {
		fileCopy := renamed
		filePtr = &fileCopy
	}

	resolvedFile, resolvedErr := resolveOutcome(
		ctx,
		driver.GetSingleMetadata,
		func(f storage.RenameFile) string { return f.Name },
		req,
		filePtr,
		fe,
		observe,
		true,
		s.logger,
	)
	return singleOutcome{file: resolvedFile, err: resolvedErr}
}
