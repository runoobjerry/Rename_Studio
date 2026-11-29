package cloud

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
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
	Auth                   storage.AuthService
	HTTPClient             *http.Client
	Timeout                time.Duration
	Clock                  Clock
	Logger                 *logging.Logger
	TransportReadErrorMsg  string
	TransportWriteErrorMsg string
	MapError               func(status int, header http.Header, body []byte) *fault.Error
	IsRetryableStatus      func(status int, mapped *fault.Error) bool
	Backoff                func(attempt int) time.Duration
	// MaxAuthRefreshes limits 401-triggered force-refreshes per call (0 means bounded only by RetryBudget).
	MaxAuthRefreshes int
}

// Request describes a single logical cloud HTTP call.
type Request struct {
	Method  string
	URL     string
	Headers map[string]string
	Body    []byte
	Writing bool
	Budget  *RetryBudget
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
	httpClient := cfg.HTTPClient
	owns := false
	if httpClient == nil {
		httpClient = NewHTTPClient(timeout)
		owns = true
	}
	if cfg.LogModule == "" {
		cfg.LogModule = "Cloud"
	}
	if cfg.TransportReadErrorMsg == "" {
		cfg.TransportReadErrorMsg = "Cloud provider request failed"
	}
	if cfg.TransportWriteErrorMsg == "" {
		cfg.TransportWriteErrorMsg = "Remote write outcome is unknown; metadata must be checked"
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

// Auth returns the bound storage.AuthService.
func (c *Client) Auth() storage.AuthService { return c.cfg.Auth }

// Clock returns the configured Clock.
func (c *Client) Clock() Clock { return c.clock }

// Cooldown returns the connection-level throttling gate shared across requests.
func (c *Client) Cooldown() *ConnectionCooldown { return c.cooldown }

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
	budget := req.Budget
	if budget == nil {
		budget = &RetryBudget{}
	}
	forceRefresh := false
	authRefreshes := 0

	for {
		attempt := budget.Used
		if err := c.cooldown.Wait(ctx); err != nil {
			return Response{}, err
		}
		token, err := c.cfg.Auth.AccessToken(ctx, forceRefresh)
		if err != nil {
			return Response{}, err
		}
		forceRefresh = false
		// Token refresh may yield while another response extends the cooldown.
		if err := c.cooldown.Wait(ctx); err != nil {
			return Response{}, err
		}

		attemptStarted := time.Now()
		budget.Used++

		resp, body, transportErr := c.sendOnce(ctx, req, token)
		elapsedMS := float64(time.Since(attemptStarted)) / float64(time.Millisecond)
		if transportErr != nil {
			c.Log(slog.LevelDebug, "Provider request transport failed method=%s writing=%t attempt=%d duration_ms=%.2f",
				req.Method, req.Writing, attempt+1, elapsedMS)
			if req.Writing {
				return Response{}, &fault.Error{
					Code:    fault.RenameOutcomeUnknown,
					Message: c.cfg.TransportWriteErrorMsg,
					Details: map[string]any{"provider_type": c.cfg.ProviderType},
					Cause:   transportErr,
				}
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				return Response{}, ctx.Err()
			}
			if budget.Available() {
				delay := c.cfg.Backoff(attempt)
				c.Log(slog.LevelDebug, "Retrying provider read after transport failure retry_after_ms=%.0f",
					float64(delay)/float64(time.Millisecond))
				if err := c.clock.Sleep(ctx, delay); err != nil {
					return Response{}, err
				}
				continue
			}
			return Response{}, &fault.Error{
				Code:    fault.Provider,
				Message: c.cfg.TransportReadErrorMsg,
				Details: map[string]any{"provider_type": c.cfg.ProviderType},
				Cause:   transportErr,
			}
		}

		c.Log(slog.LevelDebug, "Provider responded method=%s writing=%t attempt=%d status=%d duration_ms=%.2f",
			req.Method, req.Writing, attempt+1, resp.StatusCode, elapsedMS)

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return Response{
				StatusCode: resp.StatusCode,
				Header:     resp.Header,
				Body:       body,
			}, nil
		}

		mapped := c.cfg.MapError(resp.StatusCode, resp.Header, body)

		if resp.StatusCode == http.StatusTooManyRequests || mapped.Code == fault.RateLimit {
			delay := c.RetryDelay(resp.Header.Get("Retry-After"), attempt)
			c.cooldown.Defer(delay)
			c.Log(slog.LevelWarn, "Rate limit reached status=%d retry_after_ms=%.0f error_code=RATE_LIMIT_ERROR",
				resp.StatusCode, float64(delay)/float64(time.Millisecond))
			if budget.Available() {
				c.Log(slog.LevelDebug, "Retrying a throttled provider request")
				continue
			}
			return Response{}, mapped
		}

		if resp.StatusCode == http.StatusUnauthorized && budget.Available() &&
			(c.cfg.MaxAuthRefreshes == 0 || authRefreshes < c.cfg.MaxAuthRefreshes) {
			c.Log(slog.LevelDebug, "Retrying provider request after refreshing authorization status=401")
			forceRefresh = true
			authRefreshes++
			continue
		}

		if req.Writing && (resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500) {
			return Response{}, &fault.Error{
				Code:    fault.RenameOutcomeUnknown,
				Message: c.cfg.TransportWriteErrorMsg,
				Details: mapped.Details,
			}
		}

		if !req.Writing && c.cfg.IsRetryableStatus(resp.StatusCode, mapped) && budget.Available() {
			delay := c.RetryDelay(resp.Header.Get("Retry-After"), attempt)
			c.Log(slog.LevelDebug, "Retrying provider request status=%d retry_after_ms=%.0f",
				resp.StatusCode, float64(delay)/float64(time.Millisecond))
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
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, nil, err
	}
	body, readErr := readBounded(resp.Body, MaxAPIResponseBytes)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, nil, readErr
	}
	return resp, body, nil
}
