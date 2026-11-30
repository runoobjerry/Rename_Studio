package cloud

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

// ErrorSpec describes how an HTTP status or upstream error code maps to a fault.Error.
type ErrorSpec struct {
	Code    fault.Code
	Message string
	Reason  string
}

// NewMappedError builds a sanitized *fault.Error from spec and provider status diagnostics.
func NewMappedError(providerType, statusKey string, status int, codes []string, spec ErrorSpec) *fault.Error {
	details := HTTPErrorDetails(providerType, status, codes)
	if statusKey != "" {
		details[statusKey] = status
	}
	if spec.Reason != "" {
		details["reason"] = spec.Reason
	}
	return &fault.Error{
		Code:    spec.Code,
		Message: spec.Message,
		Details: details,
	}
}

// HTTPErrorDetails constructs sanitized public diagnostic details for a cloud HTTP failure.
func HTTPErrorDetails(providerType string, status int, codes []string) map[string]any {
	details := map[string]any{
		"provider_type":   providerType,
		"provider_status": status,
	}
	if len(codes) > 0 {
		details["provider_codes"] = slices.Clone(codes)
	}
	return details
}

// AuthResponseError classifies OAuth token-endpoint and account-profile HTTP failures
// without exposing raw upstream response text.
func AuthResponseError(providerType string, status int, service string, isToken bool) *fault.Error {
	details := HTTPErrorDetails(providerType, status, nil)
	if status == http.StatusTooManyRequests {
		return &fault.Error{
			Code:    fault.RateLimit,
			Message: fmt.Sprintf("%s is rate limited; try again later", service),
			Details: details,
		}
	}
	isAuthReject := status == http.StatusUnauthorized || status == http.StatusForbidden ||
		(isToken && status == http.StatusBadRequest)
	if isAuthReject {
		return &fault.Error{
			Code:    fault.Authentication,
			Message: fmt.Sprintf("%s authorization was rejected; check the connection", service),
			Details: details,
		}
	}
	return &fault.Error{
		Code:    fault.Provider,
		Message: fmt.Sprintf("%s request failed", service),
		Details: details,
	}
}
