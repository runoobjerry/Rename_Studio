package httpapi

import (
	"errors"
	"net/http"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

type errorResponse struct {
	Error publicError `json:"error"`
}

type publicError struct {
	Code    fault.Code     `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

func statusFor(code fault.Code) int {
	switch code {
	case fault.Application:
		return http.StatusBadRequest
	case fault.Authentication:
		return http.StatusUnauthorized
	case fault.PermissionDenied:
		return http.StatusForbidden
	case fault.NotFound, fault.PreviewNotFound:
		return http.StatusNotFound
	case fault.StorageChanged, fault.StorageBusy, fault.PreviewExpired, fault.AccountAlreadyConnected, fault.RenameConflict:
		return http.StatusConflict
	case fault.RequestValidation, fault.Validation, fault.RuleConfiguration:
		return http.StatusUnprocessableEntity
	case fault.RateLimit:
		return http.StatusTooManyRequests
	case fault.Provider, fault.RenameOutcomeUnknown:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

func encodeError(err error, requestID string) (int, errorResponse) {
	if e, ok := errors.AsType[*fault.Error](err); ok {
		if status := statusFor(e.Code); status != http.StatusInternalServerError {
			details := e.Details
			if details == nil {
				details = map[string]any{}
			}
			return status, errorResponse{publicError{e.Code, e.Message, details}}
		}
	}
	return http.StatusInternalServerError, errorResponse{publicError{
		fault.Internal, "An unexpected error occurred", map[string]any{"request_id": requestID},
	}}
}
