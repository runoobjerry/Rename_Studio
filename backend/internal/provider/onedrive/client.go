package onedrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/cloud"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

var errInvalidGraphJSON = errors.New("invalid graph json")

// ClientOptions configures optional collaborators for OneDrive's Graph API client.
type ClientOptions struct {
	HTTPClient *http.Client
	Timeout    time.Duration
	Clock      cloud.Clock
	Logger     *logging.Logger
}

// Client wraps cloud.Client with Microsoft Graph JSON encoding, error mapping,
// and batch sub-response throttling diagnostics.
type Client struct {
	base *cloud.Client
}

// NewClient constructs a Graph API client for OneDrive.
func NewClient(auth storage.AuthService, opts ClientOptions) *Client {
	base := cloud.NewClient(cloud.ClientConfig{
		ProviderType:           ProviderType,
		LogModule:              "OneDrive",
		Auth:                   auth,
		HTTPClient:             opts.HTTPClient,
		Timeout:                opts.Timeout,
		Clock:                  opts.Clock,
		Logger:                 opts.Logger,
		TransportReadErrorMsg:  "Microsoft Graph request failed",
		TransportWriteErrorMsg: "Remote write outcome is unknown; metadata must be checked",
		MapError: func(status int, _ http.Header, body []byte) *fault.Error {
			return MapGraphError(status, ExtractGraphCodes(body))
		},
	})
	return &Client{base: base}
}

func (c *Client) Auth() storage.AuthService { return c.base.Auth() }
func (c *Client) Clock() cloud.Clock        { return c.base.Clock() }
func (c *Client) Close() error              { return c.base.Close() }

func (c *Client) Log(level slog.Level, format string, args ...any) {
	c.base.Log(level, format, args...)
}

// RetryDelay resolves a Retry-After header value with OneDrive's exponential backoff fallback.
func (c *Client) RetryDelay(value string, attempt int) time.Duration {
	return c.base.RetryDelay(value, attempt)
}

// DoJSON sends a Microsoft Graph request and decodes the response object directly into out.
// Non-object or unreadable 2xx payloads map to RenameOutcomeUnknown when writing is true.
func (c *Client) DoJSON(
	ctx context.Context,
	method string,
	endpoint string,
	reqBody any,
	writing bool,
	out any,
	budget *cloud.RetryBudget,
) error {
	var body []byte
	var headers map[string]string
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = encoded
		headers = map[string]string{"Content-Type": "application/json"}
	}

	resp, err := c.base.Do(ctx, cloud.Request{
		Method:  method,
		URL:     endpoint,
		Headers: headers,
		Body:    body,
		Writing: writing,
		Budget:  budget,
	})
	if err != nil {
		return err
	}

	if err := decodeJSONObjectInto(resp.Body, out); err != nil {
		if writing {
			return &fault.Error{
				Code:    fault.RenameOutcomeUnknown,
				Message: "Microsoft Graph returned an unreadable write response",
				Cause:   err,
			}
		}
		return &fault.Error{
			Code:    fault.Provider,
			Message: "Microsoft Graph returned invalid data",
			Details: map[string]any{"provider_type": ProviderType},
			Cause:   fmt.Errorf("%w: %v", errInvalidGraphJSON, err),
		}
	}
	return nil
}

// RecordBatchThrottle inspects Graph $batch sub-responses for 429 statuses and extends
// the shared connection cooldown accordingly.
func (c *Client) RecordBatchThrottle(responses []*batchSubResponse, attempt int) {
	count := 0
	var longestDelay time.Duration
	for _, sub := range responses {
		if sub == nil {
			continue
		}
		status, ok := sub.statusCode()
		if !ok || status != http.StatusTooManyRequests {
			continue
		}
		delay := c.RetryDelay(sub.retryAfterHeader(), attempt)
		c.base.Cooldown().Defer(delay)
		count++
		if delay > longestDelay {
			longestDelay = delay
		}
	}
	if count > 0 {
		c.Log(slog.LevelWarn, "Provider group throttled status=429 item_count=%d retry_after_ms=%.0f error_code=RATE_LIMIT_ERROR",
			count, float64(longestDelay)/float64(time.Millisecond))
	}
}

type graphErrorEnvelope struct {
	Error *graphErrorNode `json:"error"`
}

type graphErrorNode struct {
	Code            string          `json:"code"`
	InnerError      *graphErrorNode `json:"innerError"`
	InnerErrorLower *graphErrorNode `json:"innererror"`
}

// ExtractGraphCodes walks a Microsoft Graph error payload and extracts outer and innerError codes.
func ExtractGraphCodes(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var env graphErrorEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil
	}
	var codes []string
	for cur := env.Error; cur != nil; {
		if cur.Code != "" {
			codes = append(codes, cur.Code)
		}
		if cur.InnerError != nil {
			cur = cur.InnerError
		} else {
			cur = cur.InnerErrorLower
		}
	}
	return codes
}

type graphErrorSpec struct {
	code    fault.Code
	message string
	reason  string
}

var graphStatusSpecs = map[int]graphErrorSpec{
	http.StatusUnauthorized:       {fault.Authentication, "OneDrive authorization failed", ""},
	http.StatusForbidden:          {fault.PermissionDenied, "OneDrive permission denied", ""},
	http.StatusNotFound:           {fault.NotFound, "OneDrive item was not found", ""},
	http.StatusPreconditionFailed: {fault.RenameConflict, "OneDrive item changed before the request could be applied", "SOURCE_CHANGED"},
	http.StatusConflict:           {fault.RenameConflict, "OneDrive rename conflict", ""},
	http.StatusTooManyRequests:    {fault.RateLimit, "Microsoft Graph rate limit reached", ""},
	http.StatusBadRequest:         {fault.Validation, "Microsoft Graph rejected the request", ""},
}

// MapGraphError maps Microsoft Graph HTTP statuses and error codes into stable application faults
// without exposing raw upstream error messages.
func MapGraphError(status int, codes []string) *fault.Error {
	details := cloud.HTTPErrorDetails(ProviderType, status, codes)
	details["graph_status"] = status

	spec, ok := graphStatusSpecs[status]
	if !ok {
		spec = graphErrorSpec{fault.Provider, "Microsoft Graph request failed", ""}
	}
	if status == http.StatusBadRequest || status == http.StatusConflict {
		switch {
		case slices.Contains(codes, "resourceModified"):
			spec = graphStatusSpecs[http.StatusPreconditionFailed]
		case slices.Contains(codes, "nameAlreadyExists"):
			spec = graphErrorSpec{fault.RenameConflict, "An item with the target name already exists in OneDrive", ""}
		}
	}
	if spec.reason != "" {
		details["reason"] = spec.reason
	}
	return &fault.Error{
		Code:    spec.code,
		Message: spec.message,
		Details: details,
	}
}

func isJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

func decodeJSONObjectInto(raw []byte, out any) error {
	if !isJSONObject(raw) {
		return io.ErrUnexpectedEOF
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(out); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return nil
}

type batchRequest struct {
	Requests []batchSubRequest `json:"requests"`
}

type batchSubRequest struct {
	ID      string            `json:"id"`
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    any               `json:"body,omitempty"`
}

type batchResponse struct {
	Responses []*batchSubResponse `json:"responses"`
}

type batchSubResponse struct {
	ID      json.RawMessage `json:"id"`
	Status  json.RawMessage `json:"status"`
	Headers map[string]any  `json:"headers"`
	Body    json.RawMessage `json:"body"`
}

func (r *batchSubResponse) idString() (string, bool) {
	trimmed := bytes.TrimSpace(r.ID)
	if len(trimmed) == 0 {
		return "", false
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", false
		}
		return s, true
	}
	if n, err := strconv.ParseInt(string(trimmed), 10, 64); err == nil {
		return strconv.FormatInt(n, 10), true
	}
	return "", false
}

func (r *batchSubResponse) statusCode() (int, bool) {
	n, err := strconv.Atoi(string(bytes.TrimSpace(r.Status)))
	if err != nil {
		return 0, false
	}
	return n, true
}

func (r *batchSubResponse) retryAfterHeader() string {
	for k, v := range r.Headers {
		if strings.EqualFold(k, "Retry-After") {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}
