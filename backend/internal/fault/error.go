// Package fault carries stable public diagnostics independently of HTTP.
package fault

import (
	"encoding/json"
	"errors"
)

type Code string

const (
	Application             Code = "APPLICATION_ERROR"
	Authentication          Code = "AUTHENTICATION_ERROR"
	PermissionDenied        Code = "PERMISSION_DENIED"
	NotFound                Code = "NOT_FOUND"
	PreviewNotFound         Code = "PREVIEW_NOT_FOUND"
	PreviewExpired          Code = "PREVIEW_EXPIRED"
	StorageChanged          Code = "STORAGE_CONNECTION_CHANGED"
	StorageBusy             Code = "STORAGE_BUSY"
	AccountAlreadyConnected Code = "STORAGE_ACCOUNT_ALREADY_CONNECTED"
	RenameConflict          Code = "RENAME_CONFLICT"
	RequestValidation       Code = "REQUEST_VALIDATION_ERROR"
	Validation              Code = "VALIDATION_ERROR"
	RuleConfiguration       Code = "RULE_CONFIGURATION_ERROR"
	RateLimit               Code = "RATE_LIMIT_ERROR"
	Provider                Code = "PROVIDER_ERROR"
	RenameOutcomeUnknown    Code = "RENAME_OUTCOME_UNKNOWN"
	Internal                Code = "INTERNAL_ERROR"
)

// ErrWriteMayStillCommit marks an uncertain write that may complete after the client stops waiting.
var ErrWriteMayStillCommit = errors.New("remote write may still commit")

// Only Message and Details intended for public display belong in an Error.
// Cause is available through errors.Is/As and never sent to a client.
type Error struct {
	Code    Code
	Message string
	Details map[string]any
	Cause   error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Cause }

// ValidationIssue describes a single request or rule-configuration validation failure.
type ValidationIssue struct {
	Type  string          `json:"type"`
	Loc   []any           `json:"loc"`
	Msg   string          `json:"msg"`
	Ctx   map[string]any  `json:"ctx,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

// NewValidationError builds a RequestValidation fault containing structured validation issues.
func NewValidationError(issues []ValidationIssue) *Error {
	return &Error{
		Code:    RequestValidation,
		Message: "Request validation failed",
		Details: map[string]any{"errors": issues},
	}
}
