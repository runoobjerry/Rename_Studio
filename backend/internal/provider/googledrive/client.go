package googledrive

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

// ClientOptions configures optional collaborators for Google Drive's API client.
type ClientOptions struct {
	HTTPClient *http.Client
	Timeout    time.Duration
	Clock      cloud.Clock
	Logger     *logging.Logger
}

// Client wraps *cloud.Client with Google Drive error reason extraction,
// 403 rate-limit classification, single 401 refresh bounding, and batch throttling diagnostics.
type Client struct {
	*cloud.Client
}

// NewClient constructs a Google Drive API client.
func NewClient(auth storage.AuthService, opts ClientOptions) *Client {
	return &Client{
		Client: cloud.NewClient(cloud.ClientConfig{
			ProviderType:           ProviderType,
			LogModule:              "GoogleDrive",
			Auth:                   auth,
			HTTPClient:             opts.HTTPClient,
			Timeout:                opts.Timeout,
			Clock:                  opts.Clock,
			Logger:                 opts.Logger,
			TransportReadErrorMsg:  "Google Drive is unavailable",
			TransportWriteErrorMsg: "Google Drive write outcome is unknown; verify metadata before continuing",
			MapError: func(status int, _ http.Header, body []byte) *fault.Error {
				return MapGoogleError(status, ExtractGoogleReasons(body))
			},
			IsRetryableStatus: IsRetryableStatus,
			MaxAuthRefreshes:  1,
		}),
	}
}

// IsRetryableStatus reports whether a non-2xx Google Drive read response may be retried.
func IsRetryableStatus(status int, mapped *fault.Error) bool {
	return (mapped != nil && mapped.Code == fault.RateLimit) || status >= 500
}

// ClassifyError maps a Google Drive HTTP error response and extends the shared
// connection cooldown whenever the response indicates rate limiting.
func (c *Client) ClassifyError(status int, header http.Header, body []byte, attempt int, batchItem bool) *fault.Error {
	mapped := MapGoogleError(status, ExtractGoogleReasons(body))
	if mapped.Code == fault.RateLimit {
		delay := c.RetryDelay(header.Get("Retry-After"), attempt)
		c.Cooldown().Defer(delay)
		level := slog.LevelWarn
		if batchItem {
			level = slog.LevelDebug
		}
		c.Log(level, "Rate limit reached status=%d retry_after_ms=%.0f error_code=%s",
			status, float64(delay)/float64(time.Millisecond), mapped.Code)
	}
	return mapped
}

// ClassifyBatchErrors classifies every non-2xx batch sub-response and records
// connection-wide throttling before callers inspect individual parts.
func (c *Client) ClassifyBatchErrors(parts []batchSubResponse, attempt int) map[int]*fault.Error {
	errs := make(map[int]*fault.Error)
	throttled := 0
	for i, part := range parts {
		if part.IsSuccess() {
			continue
		}
		mapped := c.ClassifyError(part.StatusCode, part.Header, part.Body, attempt, true)
		errs[i] = mapped
		if mapped.Code == fault.RateLimit {
			throttled++
		}
	}
	if throttled > 0 {
		c.Log(slog.LevelWarn, "Provider group throttled item_count=%d error_code=RATE_LIMIT_ERROR", throttled)
	}
	return errs
}

type googleErrorEnvelope struct {
	Error *googleErrorBody `json:"error"`
}

type googleErrorBody struct {
	Errors []json.RawMessage `json:"errors"`
}

type googleErrorEntry struct {
	Reason json.RawMessage `json:"reason"`
}

// ExtractGoogleReasons extracts string error.errors[].reason entries from a Google API error body.
// Malformed bodies or non-string reason entries are ignored safely.
func ExtractGoogleReasons(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var env googleErrorEnvelope
	if err := json.Unmarshal(body, &env); err != nil || env.Error == nil || len(env.Error.Errors) == 0 {
		return nil
	}
	var reasons []string
	for _, rawEntry := range env.Error.Errors {
		var entry googleErrorEntry
		if err := json.Unmarshal(rawEntry, &entry); err != nil || len(entry.Reason) == 0 {
			continue
		}
		var reason string
		if err := json.Unmarshal(entry.Reason, &reason); err != nil {
			continue
		}
		reasons = append(reasons, reason)
	}
	return reasons
}

func isRateReason(reason string) bool {
	return reason == "rateLimitExceeded" || reason == "userRateLimitExceeded"
}

// MapGoogleError maps Google Drive HTTP statuses and error reasons into stable application faults
// without exposing raw upstream error messages.
func MapGoogleError(status int, reasons []string) *fault.Error {
	details := cloud.HTTPErrorDetails(ProviderType, status, reasons)
	details["google_status"] = status

	switch {
	case status == http.StatusUnauthorized:
		return &fault.Error{
			Code:    fault.Authentication,
			Message: "Google Drive authorization was rejected; reconnect the account",
			Details: details,
		}
	case status == http.StatusNotFound:
		return &fault.Error{
			Code:    fault.NotFound,
			Message: "Google Drive item is missing or inaccessible",
			Details: details,
		}
	case status == http.StatusTooManyRequests || (status == http.StatusForbidden && slices.ContainsFunc(reasons, isRateReason)):
		return &fault.Error{
			Code:    fault.RateLimit,
			Message: "Google Drive rate limit reached",
			Details: details,
		}
	case status == http.StatusForbidden:
		return &fault.Error{
			Code:    fault.PermissionDenied,
			Message: "Google Drive permission denied",
			Details: details,
		}
	case status == http.StatusBadRequest:
		return &fault.Error{
			Code:    fault.Validation,
			Message: "Google Drive rejected the request; refresh before continuing",
			Details: details,
		}
	default:
		return &fault.Error{
			Code:    fault.Provider,
			Message: "Google Drive request failed",
			Details: details,
		}
	}
}
