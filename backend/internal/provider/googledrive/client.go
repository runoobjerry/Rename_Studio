package googledrive

import (
	"encoding/json"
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
// 403 rate-limit classification, and a single forced refresh per request after a 401.
type Client struct {
	*cloud.Client
}

// NewClient constructs a Google Drive API client.
func NewClient(tokens storage.TokenSource, opts ClientOptions) *Client {
	return &Client{
		Client: cloud.NewClient(cloud.ClientConfig{
			ProviderType:           ProviderType,
			LogModule:              "GoogleDrive",
			Auth:                   tokens,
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

var googleStatusSpecs = map[int]cloud.ErrorSpec{
	http.StatusUnauthorized:    {Code: fault.Authentication, Message: "Google Drive authorization was rejected; reconnect the account"},
	http.StatusNotFound:        {Code: fault.NotFound, Message: "Google Drive item is missing or inaccessible"},
	http.StatusTooManyRequests: {Code: fault.RateLimit, Message: "Google Drive rate limit reached"},
	http.StatusForbidden:       {Code: fault.PermissionDenied, Message: "Google Drive permission denied"},
	http.StatusBadRequest:      {Code: fault.Validation, Message: "Google Drive rejected the request; refresh before continuing"},
}

// MapGoogleError maps Google Drive HTTP statuses and error reasons into stable application faults
// without exposing raw upstream error messages.
func MapGoogleError(status int, reasons []string) *fault.Error {
	spec, ok := googleStatusSpecs[status]
	if !ok {
		spec = cloud.ErrorSpec{
			Code:    fault.Provider,
			Message: "Google Drive request failed",
		}
	}
	if status == http.StatusForbidden && slices.ContainsFunc(reasons, isRateReason) {
		spec = googleStatusSpecs[http.StatusTooManyRequests]
	}
	return cloud.NewMappedError(ProviderType, "google_status", status, reasons, spec)
}
