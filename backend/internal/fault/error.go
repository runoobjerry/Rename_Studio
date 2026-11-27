// Package fault carries stable public diagnostics independently of HTTP.
package fault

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
