package rename

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

const defaultWriteTimeout = 5 * time.Minute

func asFault(err error, target **fault.Error) bool {
	return errors.As(err, target)
}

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

func notAttemptedError() *fault.Error {
	return &fault.Error{
		Code:    fault.Provider,
		Message: "Rename was not attempted after an unknown write outcome",
		Details: map[string]any{
			"reason":      "RENAME_NOT_ATTEMPTED",
			"stop_reason": string(fault.RenameOutcomeUnknown),
		},
	}
}

func nonEmptyDetails(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	return cloneDetails(src)
}

func extractActualName(details map[string]any) *string {
	if s, ok := details["actual_name"].(string); ok {
		v := s
		return &v
	}
	return nil
}

// resolveOutcome reconciles uncertain writes by reading current metadata by ID
// (never replaying the write), notifies the cache observer, and enforces target
// confirmation when reconciling an unknown write or executing a single rename.
func resolveOutcome[T any](
	ctx context.Context,
	readMetadata func(context.Context, string) (T, error),
	nameOf func(T) string,
	req storage.RenameRequest,
	file *T,
	fe *fault.Error,
	observe func(fileID string, file *T, err *fault.Error, targetConfirmed bool),
	requireDirectTarget bool,
	logger *logging.Logger,
) (*T, *fault.Error) {
	var unknown *fault.Error
	if isUnknownFault(fe) {
		unknown = fe
		// A lost response must be verified by resource identity, never replayed.
		if logger != nil {
			logger.Printf(slog.LevelDebug, "Rename", "Checking metadata after an uncertain write")
		}
		verified, metaErr := readMetadata(ctx, req.FileID)
		if metaErr != nil {
			var metaFault *fault.Error
			if logger != nil {
				if asFault(metaErr, &metaFault) {
					logger.Printf(slog.LevelDebug, "Rename", "Write metadata could not be verified error_code=%s", metaFault.Code)
				} else {
					logger.Printf(slog.LevelDebug, "Rename", "Write metadata could not be verified")
				}
			}
			file = nil
			fe = unknown
		} else {
			v := verified
			file = &v
			fe = nil
		}
	}

	targetConfirmed := fe == nil && file != nil && nameOf(*file) == req.NewName
	if observe != nil {
		observe(req.FileID, file, fe, targetConfirmed)
	}
	// Direct batch responses keep the Provider's outcome, while cache updates require a confirmed name.
	if fe != nil || targetConfirmed || (unknown == nil && !requireDirectTarget) {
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
	details["actual_name"] = nameOf(*file)
	return nil, &fault.Error{
		Code:    fault.Provider,
		Message: "Rename target was not reached; current name was verified",
		Details: details,
		Cause:   cause,
	}
}
