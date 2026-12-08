package rename

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

const (
	defaultWriteTimeout = 5 * time.Minute
	reconcileTimeout    = 30 * time.Second
	writeDeadline       = "RENAME_WRITE_DEADLINE"
	writeStopped        = "RENAME_DISPATCH_STOPPED"
)

func isUnknownFault(fe *fault.Error) bool {
	return fe != nil && fe.Code == fault.RenameOutcomeUnknown
}

func failureStatus(fe *fault.Error) ItemStatus {
	if fe.Code == fault.RenameOutcomeUnknown {
		return StatusUnknown
	}
	if reason, ok := fe.Details["reason"].(string); ok && reason == "RENAME_NOT_ATTEMPTED" {
		return StatusSkipped
	}
	return StatusFailed
}

func notAttemptedError(reason string) *fault.Error {
	return &fault.Error{
		Code:    fault.Provider,
		Message: "Rename was not attempted before dispatch stopped",
		Details: map[string]any{
			"reason":      "RENAME_NOT_ATTEMPTED",
			"stop_reason": reason,
		},
	}
}

func writeNotStarted(err error) error {
	return &fault.Error{
		Code: fault.Provider, Message: "Rename dispatch stopped before any write started",
		Details: map[string]any{"execution_started": false}, Cause: err,
	}
}

func dispatchInterrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, scheduler.ErrStopped)
}

func runDetached[T any](
	ctx context.Context,
	writes *scheduler.Scheduler,
	fn func(context.Context) (T, error),
) (T, error) {
	var zero T
	accepted, finish, err := writes.Accept(ctx)
	if err != nil {
		return zero, writeNotStarted(err)
	}
	type result struct {
		resp T
		err  error
	}
	done := make(chan result, 1)
	go func() {
		defer finish()
		resp, err := fn(accepted)
		done <- result{resp: resp, err: err}
	}()
	select {
	case res := <-done:
		return res.resp, res.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

type itemWriteSpec[T any] struct {
	req     storage.RenameRequest
	write   func(context.Context) (T, error)
	read    func(context.Context, string) (T, error)
	nameOf  func(T) string
	observe func(fileID string, file *T, err *fault.Error, targetConfirmed bool)
	logger  *logging.Logger
}

type itemWriteResult[T any] struct {
	file      *T
	fault     *fault.Error
	err       error
	attempted bool
}

func callProvider[T any](call func() (T, error)) (value T, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("rename provider panicked: %v", recovered)
		}
	}()
	return call()
}

func runItemWrite[T any](op *scheduler.Operation, spec itemWriteSpec[T]) itemWriteResult[T] {
	ctx, work := op.Work()
	value, err := callProvider(func() (T, error) { return spec.write(ctx) })
	out := itemWriteResult[T]{attempted: work.Attempted()}
	if err == nil {
		out.file = &value
	} else if fe, ok := errors.AsType[*fault.Error](err); ok {
		out.fault = fe
	} else {
		if !out.attempted {
			out.err = err
			return out
		}
		out.fault = &fault.Error{
			Code:    fault.RenameOutcomeUnknown,
			Message: "Provider could not confirm the write outcome",
			Cause:   err,
		}
	}
	if isUnknownFault(out.fault) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), reconcileTimeout)
		defer cancel()
	}
	out.file, out.fault = resolveOutcome(ctx, spec, out.file, out.fault)
	work.Resolve(isUnknownFault(out.fault))
	return out
}

func nonEmptyDetails(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	return cloneDetails(src)
}

func extractActualName(details map[string]any) *string {
	if s, ok := details["actual_name"].(string); ok {
		return new(s)
	}
	return nil
}

// resolveOutcome reconciles uncertain writes by reading current metadata by ID
// (never replaying the write), notifies the cache observer, and enforces target
// confirmation for both paths.
func resolveOutcome[T any](
	ctx context.Context,
	spec itemWriteSpec[T],
	file *T,
	fe *fault.Error,
) (*T, *fault.Error) {
	var unknown *fault.Error
	if isUnknownFault(fe) {
		unknown = fe
		// A lost response must be verified by resource identity, never replayed.
		if spec.logger != nil {
			spec.logger.Printf(slog.LevelDebug, "Rename", "Checking metadata after an uncertain write")
		}
		readMetadata := func(ctx context.Context, fileID string) (T, error) {
			return callProvider(func() (T, error) { return spec.read(ctx, fileID) })
		}
		var confirmed *T
		var metaErr error
		if errors.Is(unknown, fault.ErrWriteMayStillCommit) {
			confirmed, metaErr = pollRenameTarget(ctx, readMetadata, spec.nameOf, spec.req)
		} else {
			var verified T
			verified, metaErr = readMetadata(ctx, spec.req.FileID)
			if metaErr == nil {
				confirmed = &verified
			}
		}
		if metaErr != nil && spec.logger != nil {
			if metaFault, ok := errors.AsType[*fault.Error](metaErr); ok {
				spec.logger.Printf(slog.LevelDebug, "Rename", "Write metadata could not be verified error_code=%s", metaFault.Code)
			} else {
				spec.logger.Printf(slog.LevelDebug, "Rename", "Write metadata could not be verified")
			}
		}
		file = confirmed
		if confirmed != nil {
			fe = nil
		}
	}

	targetConfirmed := fe == nil && spec.nameOf(*file) == spec.req.NewName
	spec.observe(spec.req.FileID, file, fe, targetConfirmed)
	if fe != nil || targetConfirmed {
		return file, fe
	}

	details := map[string]any{}
	var cause error
	if unknown != nil {
		if cloned := cloneDetails(unknown.Details); cloned != nil {
			details = cloned
		}
		cause = unknown
	}
	details["actual_name"] = spec.nameOf(*file)
	return nil, &fault.Error{
		Code:    fault.Provider,
		Message: "Rename target was not reached; current name was verified",
		Details: details,
		Cause:   cause,
	}
}

// A different name can precede a late commit. Only the target name resolves this kind of uncertainty.
func pollRenameTarget[T any](
	ctx context.Context,
	readMetadata func(context.Context, string) (T, error),
	nameOf func(T) string,
	req storage.RenameRequest,
) (*T, error) {
	var lastErr error
	for _, delay := range [...]time.Duration{0, 500 * time.Millisecond, time.Second} {
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			}
		}
		file, err := readMetadata(ctx, req.FileID)
		if err == nil && nameOf(file) == req.NewName {
			return &file, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
