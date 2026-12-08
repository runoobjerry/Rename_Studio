package cloud

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio/backend/internal/rename/scheduler"
	"github.com/runoobjerry/Rename_Studio/backend/internal/storage"
)

const (
	// DefaultAPITimeout matches the 30s timeout used for cloud API requests.
	DefaultAPITimeout = 30 * time.Second
	// MaxAPIResponseBytes bounds cloud API response payloads.
	MaxAPIResponseBytes = 32 << 20
)

// ClientConfig configures a shared cloud API client for a specific provider.
type ClientConfig struct {
	ProviderType           string
	LogModule              string
	Auth                   storage.TokenSource
	HTTPClient             *http.Client
	Timeout                time.Duration
	Clock                  Clock
	Logger                 *logging.Logger
	TransportReadErrorMsg  string
	TransportWriteErrorMsg string
	ApplyAuth              func(req *http.Request, token string)
	InspectSuccess         func(status int, header http.Header, body []byte) *fault.Error
	MapError               func(status int, header http.Header, body []byte) *fault.Error
	IsRetryableStatus      func(status int, mapped *fault.Error) bool
	Backoff                func(attempt int) time.Duration
	// MaxAuthRefreshes limits 401-triggered force-refreshes per call (0 means bounded only by the request's retry limit).
	MaxAuthRefreshes int
}

// Request describes a single logical cloud HTTP call.
type Request struct {
	Method  string
	URL     string
	Headers map[string]string
	Body    []byte
	Writing bool
	// Accept classifies a successful write response before releasing its permit.
	Accept func([]byte) error
}

// Response carries a successful 2xx cloud HTTP response.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// Client executes authenticated cloud HTTP requests with shared connection-level
// throttling, retry budgets, 401 token refresh, write-uncertainty classification,
// and sanitized request logging.
type Client struct {
	cfg            ClientConfig
	clock          Clock
	httpClient     *http.Client
	ownsHTTPClient bool
	cooldown       *ConnectionCooldown
}

// NewClient constructs a cloud API Client.
func NewClient(cfg ClientConfig) *Client {
	clk := defaultClock(cfg.Clock)
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultAPITimeout
	}
	cfg.Timeout = timeout
	httpClient := cfg.HTTPClient
	owns := false
	if httpClient == nil {
		httpClient = NewHTTPClient(timeout)
		owns = true
	}
	cfg.LogModule = cmp.Or(cfg.LogModule, "Cloud")
	cfg.TransportReadErrorMsg = cmp.Or(cfg.TransportReadErrorMsg, "Cloud provider request failed")
	cfg.TransportWriteErrorMsg = cmp.Or(cfg.TransportWriteErrorMsg, "Remote write outcome is unknown; metadata must be checked")
	if cfg.ApplyAuth == nil {
		cfg.ApplyAuth = func(req *http.Request, token string) {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	if cfg.Backoff == nil {
		cfg.Backoff = BackoffDelay
	}
	if cfg.IsRetryableStatus == nil {
		cfg.IsRetryableStatus = DefaultRetryableStatus
	}
	if cfg.MapError == nil {
		cfg.MapError = func(status int, _ http.Header, _ []byte) *fault.Error {
			return &fault.Error{
				Code:    fault.Provider,
				Message: cfg.TransportReadErrorMsg,
				Details: HTTPErrorDetails(cfg.ProviderType, status, nil),
			}
		}
	}
	return &Client{
		cfg:            cfg,
		clock:          clk,
		httpClient:     httpClient,
		ownsHTTPClient: owns,
		cooldown:       NewConnectionCooldown(clk),
	}
}

// DefaultRetryableStatus reports whether an HTTP status is retryable for reads.
func DefaultRetryableStatus(status int, mapped *fault.Error) bool {
	if mapped != nil && mapped.Code == fault.RateLimit {
		return true
	}
	switch status {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// RetryDelay calculates the delay for a Retry-After header using the client's backoff fallback.
func (c *Client) RetryDelay(headerValue string, attempt int) time.Duration {
	return RetryAfterDelay(headerValue, c.cfg.Backoff(attempt), c.clock.Now())
}

// Log writes a sanitized log entry if a logger is configured.
func (c *Client) Log(level slog.Level, format string, args ...any) {
	if c.cfg.Logger != nil {
		c.cfg.Logger.Printf(level, c.cfg.LogModule, format, args...)
	}
}

// Close releases idle HTTP connections if this Client owns its *http.Client.
func (c *Client) Close() error {
	if c.ownsHTTPClient {
		c.httpClient.CloseIdleConnections()
	}
	return nil
}

// Do executes req with shared cooldown, token acquisition, retry budget, and error classification.
func (c *Client) Do(ctx context.Context, req Request) (Response, error) {
	attempts := 0
	forceRefresh := false
	authRefreshes := 0
	var refused *fault.Error

	interrupted := func(err error) error {
		_, isFault := errors.AsType[*fault.Error](err)
		if refused != nil && !isFault &&
			(ctx.Err() != nil || errors.Is(err, scheduler.ErrStopped)) {
			return refused
		}
		return err
	}

	for {
		if err := c.cooldown.Wait(ctx); err != nil {
			return Response{}, interrupted(err)
		}
		token, err := c.cfg.Auth.AccessToken(ctx, forceRefresh)
		if err != nil {
			return Response{}, interrupted(err)
		}
		forceRefresh = false
		if err := c.cooldown.Wait(ctx); err != nil {
			return Response{}, interrupted(err)
		}

		attempt := attempts
		var response Response
		var mapped *fault.Error
		var transportErr error
		var throttled bool
		var authRejected bool
		send := func(ioCtx context.Context) error {
			if req.Writing {
				var cancel context.CancelFunc
				ioCtx, cancel = context.WithTimeout(ioCtx, c.cfg.Timeout)
				defer cancel()
			}
			started := time.Now()
			attempts++
			resp, body, err := c.sendOnce(ioCtx, req, token)
			elapsed := float64(time.Since(started)) / float64(time.Millisecond)
			if err != nil {
				c.Log(slog.LevelDebug, "Provider request transport failed method=%s writing=%t attempt=%d duration_ms=%.2f",
					req.Method, req.Writing, attempt+1, elapsed)
				if req.Writing {
					return &fault.Error{
						Code: fault.RenameOutcomeUnknown, Message: c.cfg.TransportWriteErrorMsg,
						Details: map[string]any{"provider_type": c.cfg.ProviderType},
						Cause:   errors.Join(fault.ErrWriteMayStillCommit, err),
					}
				}
				transportErr = err
				return nil
			}

			c.Log(slog.LevelDebug, "Provider responded method=%s writing=%t attempt=%d status=%d duration_ms=%.2f",
				req.Method, req.Writing, attempt+1, resp.StatusCode, elapsed)
			response = Response{StatusCode: resp.StatusCode, Header: resp.Header, Body: body}
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if c.cfg.InspectSuccess != nil {
					mapped = c.cfg.InspectSuccess(resp.StatusCode, resp.Header, body)
				}
				if mapped == nil {
					if req.Accept != nil {
						return req.Accept(body)
					}
					return nil
				}
				authRejected = mapped.Code == fault.Authentication
			} else {
				mapped = c.cfg.MapError(resp.StatusCode, resp.Header, body)
				authRejected = resp.StatusCode == http.StatusUnauthorized
			}

			throttled = resp.StatusCode == http.StatusTooManyRequests || mapped.Code == fault.RateLimit
			if throttled {
				delay := c.RetryDelay(resp.Header.Get("Retry-After"), attempt)
				c.cooldown.Defer(delay)
				c.Log(slog.LevelWarn, "Rate limit reached status=%d retry_after_ms=%.0f error_code=RATE_LIMIT_ERROR",
					resp.StatusCode, float64(delay)/float64(time.Millisecond))
			} else if req.Writing && (resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500) {
				return &fault.Error{
					Code: fault.RenameOutcomeUnknown, Message: c.cfg.TransportWriteErrorMsg, Details: mapped.Details,
					Cause: fault.ErrWriteMayStillCommit,
				}
			}
			return nil
		}

		if req.Writing {
			err = scheduler.Attempt(ctx, c.cooldown.Until, send)
		} else {
			err = send(ctx)
		}
		if err != nil {
			return Response{}, interrupted(err)
		}
		if transportErr != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return Response{}, ctx.Err()
			}
			if attempts <= MaxRetries {
				delay := c.cfg.Backoff(attempt)
				c.Log(slog.LevelDebug, "Retrying provider read after transport failure retry_after_ms=%.0f",
					float64(delay)/float64(time.Millisecond))
				if err := c.clock.Sleep(ctx, delay); err != nil {
					return Response{}, err
				}
				continue
			}
			return Response{}, &fault.Error{
				Code: fault.Provider, Message: c.cfg.TransportReadErrorMsg,
				Details: map[string]any{"provider_type": c.cfg.ProviderType}, Cause: transportErr,
			}
		}
		if mapped == nil {
			return response, nil
		}
		if throttled {
			if attempts <= MaxRetries {
				if req.Writing {
					refused = mapped
				}
				c.Log(slog.LevelDebug, "Retrying a throttled provider request")
				continue
			}
			return Response{}, mapped
		}
		if authRejected && attempts <= MaxRetries &&
			(c.cfg.MaxAuthRefreshes == 0 || authRefreshes < c.cfg.MaxAuthRefreshes) {
			if req.Writing {
				refused = mapped
			}
			c.Log(slog.LevelDebug, "Retrying provider request after refreshing authorization status=%d", response.StatusCode)
			forceRefresh = true
			authRefreshes++
			continue
		}
		if !req.Writing && c.cfg.IsRetryableStatus(response.StatusCode, mapped) && attempts <= MaxRetries {
			delay := c.RetryDelay(response.Header.Get("Retry-After"), attempt)
			c.Log(slog.LevelDebug, "Retrying provider request status=%d retry_after_ms=%.0f",
				response.StatusCode, float64(delay)/float64(time.Millisecond))
			if err := c.clock.Sleep(ctx, delay); err != nil {
				return Response{}, err
			}
			continue
		}
		return Response{}, mapped
	}
}

func (c *Client) sendOnce(ctx context.Context, req Request, token string) (*http.Response, []byte, error) {
	var bodyReader io.Reader
	if req.Body != nil {
		bodyReader = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.URL, bodyReader)
	if err != nil {
		return nil, nil, err
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	c.cfg.ApplyAuth(httpReq, token)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, nil, err
	}
	body, readErr := ReadBounded(resp.Body, MaxAPIResponseBytes)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, nil, readErr
	}
	return resp, body, nil
}
