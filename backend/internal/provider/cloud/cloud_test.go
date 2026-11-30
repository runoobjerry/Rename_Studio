package cloud

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/logging"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []fakeWaiter
	waited  chan time.Time
}

type fakeWaiter struct {
	deadline time.Time
	ch       chan struct{}
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{
		now:    start.UTC(),
		waited: make(chan time.Time, 32),
	}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	c.mu.Lock()
	deadline := c.now.Add(d)
	ch := make(chan struct{})
	c.waiters = append(c.waiters, fakeWaiter{deadline: deadline, ch: ch})
	c.mu.Unlock()

	c.waited <- deadline

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *fakeClock) Advance(target time.Time) {
	c.mu.Lock()
	c.now = target.UTC()
	var remaining []fakeWaiter
	for _, w := range c.waiters {
		if !w.deadline.After(c.now) {
			close(w.ch)
		} else {
			remaining = append(remaining, w)
		}
	}
	c.waiters = remaining
	c.mu.Unlock()
}

func (c *fakeClock) NextWait(t *testing.T) time.Time {
	t.Helper()
	select {
	case d := <-c.waited:
		return d
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for clock sleep")
		return time.Time{}
	}
}

type stubAuth struct {
	tokens    []string
	calls     atomic.Int32
	forced    atomic.Int32
	accessErr error
}

func (a *stubAuth) Status() storage.AuthorizationStatus { return storage.AuthorizationStatus{Configured: true, Connected: true} }
func (a *stubAuth) Disconnect() error                   { return nil }
func (a *stubAuth) StartAuthorization(string) (storage.AuthorizationStart, error) {
	return storage.AuthorizationStart{}, nil
}
func (a *stubAuth) FinishAuthorization(context.Context, string, string) error { return nil }
func (a *stubAuth) AccessToken(_ context.Context, forceRefresh bool) (string, error) {
	idx := int(a.calls.Add(1)) - 1
	if forceRefresh {
		a.forced.Add(1)
	}
	if a.accessErr != nil {
		return "", a.accessErr
	}
	if len(a.tokens) == 0 {
		return "fixture-token", nil
	}
	if idx >= len(a.tokens) {
		return a.tokens[len(a.tokens)-1], nil
	}
	return a.tokens[idx], nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRetryAfterDelayAndBackoff(t *testing.T) {
	now := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	httpDate := now.Add(60 * time.Second).Format(http.TimeFormat)
	pastDate := now.Add(-10 * time.Second).Format(http.TimeFormat)

	cases := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"numeric", "60", 60 * time.Second},
		{"zero", "0", 0},
		{"negative", "-5", 0},
		{"http-date", httpDate, 60 * time.Second},
		{"past-date", pastDate, 0},
		{"empty", "", time.Second},
		{"invalid", "invalid", time.Second},
		{"nan", "NaN", time.Second},
		{"inf", "Inf", time.Second},
		{"neg-inf", "-Inf", time.Second},
	}
	for _, tc := range cases {
		if got := RetryAfterDelay(tc.value, time.Second, now); got != tc.want {
			t.Errorf("%s (%q): got %v, want %v", tc.name, tc.value, got, tc.want)
		}
	}

	wantBackoff := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second}
	for i, want := range wantBackoff {
		if got := BackoffDelay(i); got != want {
			t.Errorf("BackoffDelay(%d): got %v, want %v", i, got, want)
		}
	}
}

func TestConnectionCooldownExtendAndCancel(t *testing.T) {
	t0 := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	clk := newFakeClock(t0)
	cd := NewConnectionCooldown(clk)

	cd.Defer(60 * time.Second)
	waiter1Done := make(chan error, 1)
	go func() { waiter1Done <- cd.Wait(context.Background()) }()
	if got := clk.NextWait(t); !got.Equal(t0.Add(60 * time.Second)) {
		t.Fatalf("unexpected initial deadline: %v", got)
	}

	// Cancelable waiter exits immediately without disturbing waiter1.
	ctx2, cancel2 := context.WithCancel(context.Background())
	waiter2Done := make(chan error, 1)
	go func() { waiter2Done <- cd.Wait(ctx2) }()
	if got := clk.NextWait(t); !got.Equal(t0.Add(60 * time.Second)) {
		t.Fatalf("unexpected second deadline: %v", got)
	}
	cancel2()
	if err := <-waiter2Done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Extending cooldown while waiter1 sleeps forces a re-check at t0+60s.
	clk.Advance(t0.Add(5 * time.Second))
	cd.Defer(90 * time.Second) // t0+95s
	// Shorter defer must not shorten the deadline.
	clk.Advance(t0.Add(10 * time.Second))
	cd.Defer(1 * time.Second)

	clk.Advance(t0.Add(60 * time.Second))
	if got := clk.NextWait(t); !got.Equal(t0.Add(95 * time.Second)) {
		t.Fatalf("waiter did not recheck extended deadline: got %v", got)
	}
	clk.Advance(t0.Add(95 * time.Second))
	if err := <-waiter1Done; err != nil {
		t.Fatalf("waiter1 failed: %v", err)
	}
}

func TestAuthResponseErrorClassification(t *testing.T) {
	cases := []struct {
		status  int
		isToken bool
		want    fault.Code
	}{
		{429, true, fault.RateLimit},
		{429, false, fault.RateLimit},
		{400, true, fault.Authentication},
		{400, false, fault.Provider},
		{401, true, fault.Authentication},
		{401, false, fault.Authentication},
		{403, true, fault.Authentication},
		{403, false, fault.Authentication},
		{503, true, fault.Provider},
		{503, false, fault.Provider},
	}
	for _, tc := range cases {
		err := AuthResponseError("onedrive", tc.status, "test service", tc.isToken)
		if err.Code != tc.want || err.Details["provider_status"] != tc.status || err.Details["provider_type"] != "onedrive" {
			t.Fatalf("status=%d token=%t: got %+v", tc.status, tc.isToken, err)
		}
	}
}

func TestClientDisablesRedirectsAndNeverLeaksTokensInLogs(t *testing.T) {
	var secondHit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondHit.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/leaked", http.StatusFound)
	}))
	defer redirector.Close()

	var logBuf bytes.Buffer
	client := NewClient(ClientConfig{
		ProviderType: "onedrive",
		LogModule:    "OneDrive",
		Auth:         &stubAuth{tokens: []string{"fixture-secret-bearer"}},
		Logger:       logging.New(&logBuf, true),
	})
	defer func() { _ = client.Close() }()

	_, err := client.Do(context.Background(), Request{
		Method: http.MethodGet,
		URL:    redirector.URL,
	})
	if err == nil {
		t.Fatal("expected redirect response to fail rather than follow")
	}
	if secondHit.Load() {
		t.Fatal("client followed HTTP redirect and forwarded credentials")
	}
	if strings.Contains(logBuf.String(), "fixture-secret-bearer") {
		t.Fatalf("bearer token leaked in logs: %s", logBuf.String())
	}
}

func TestClientReadRetryWriteUncertaintyAnd401Refresh(t *testing.T) {
	t0 := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	noSleepClock := instantClock{now: t0}

	t.Run("read retries transport and 503 within budget", func(t *testing.T) {
		var attempts atomic.Int32
		httpClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n := attempts.Add(1)
				if n == 1 {
					return nil, errors.New("connection reset")
				}
				if n == 2 {
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Header:     http.Header{"Retry-After": []string{"0"}},
						Body:       io.NopCloser(strings.NewReader(`{}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				}, nil
			}),
		}
		c := NewClient(ClientConfig{
			ProviderType: "onedrive",
			Auth:         &stubAuth{},
			HTTPClient:   httpClient,
			Clock:        noSleepClock,
		})
		resp, err := c.Do(context.Background(), Request{Method: http.MethodGet, URL: "https://example.test/item"})
		if err != nil || string(resp.Body) != `{"ok":true}` || attempts.Load() != 3 {
			t.Fatalf("unexpected read retry result: resp=%+v err=%v attempts=%d", resp, err, attempts.Load())
		}
	})

	t.Run("write transport or 503 returns unknown without replay", func(t *testing.T) {
		for _, mode := range []string{"transport", "408", "503"} {
			var attempts atomic.Int32
			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					attempts.Add(1)
					if mode == "transport" {
						return nil, errors.New("broken pipe")
					}
					status := http.StatusServiceUnavailable
					if mode == "408" {
						status = http.StatusRequestTimeout
					}
					return &http.Response{
						StatusCode: status,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader(`{}`)),
					}, nil
				}),
			}
			c := NewClient(ClientConfig{
				ProviderType: "onedrive",
				Auth:         &stubAuth{},
				HTTPClient:   httpClient,
				Clock:        noSleepClock,
			})
			_, err := c.Do(context.Background(), Request{
				Method:  http.MethodPatch,
				URL:     "https://example.test/item",
				Body:    []byte(`{"name":"new.txt"}`),
				Writing: true,
			})
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.RenameOutcomeUnknown || attempts.Load() != 1 {
				t.Fatalf("mode %s: expected RENAME_OUTCOME_UNKNOWN after 1 attempt, got err=%v attempts=%d", mode, err, attempts.Load())
			}
		}
	})

	t.Run("401 forces token refresh and respects MaxAuthRefreshes", func(t *testing.T) {
		auth := &stubAuth{tokens: []string{"expired-tok", "fresh-tok"}}
		var attempts atomic.Int32
		httpClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				if r.Header.Get("Authorization") == "Bearer expired-tok" {
					return &http.Response{
						StatusCode: http.StatusUnauthorized,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader(`{}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				}, nil
			}),
		}
		c := NewClient(ClientConfig{
			ProviderType:     "onedrive",
			Auth:             auth,
			HTTPClient:       httpClient,
			Clock:            noSleepClock,
			MaxAuthRefreshes: 1,
		})
		resp, err := c.Do(context.Background(), Request{Method: http.MethodGet, URL: "https://example.test/item"})
		if err != nil || string(resp.Body) != `{"ok":true}` || auth.forced.Load() != 1 || attempts.Load() != 2 {
			t.Fatalf("unexpected 401 refresh result: resp=%+v err=%v forced=%d attempts=%d", resp, err, auth.forced.Load(), attempts.Load())
		}
	})
}

type instantClock struct{ now time.Time }

func (c instantClock) Now() time.Time                             { return c.now }
func (c instantClock) Sleep(context.Context, time.Duration) error { return nil }

func TestOAuthExchangeAndRefreshSingleRequestAndRedaction(t *testing.T) {
	now := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	ep := OAuthTokenEndpoint{
		ProviderType:   "onedrive",
		Service:        "onedrive authorization service",
		UnavailableMsg: "Microsoft identity service is unavailable",
	}

	for _, status := range []int{400, 401, 429, 503} {
		var calls atomic.Int32
		httpClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "" {
					t.Errorf("AuthStyleInParams must not send Basic Authorization header")
				}
				return &http.Response{
					StatusCode: status,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":"fixture-secret-body"}`)),
				}, nil
			}),
		}
		cfg := NewOAuthConfig("client-id", "", "http://localhost/cb", "https://example.test/auth", "https://example.test/token", []string{"offline_access"})

		_, err := ExchangeCode(context.Background(), httpClient, cfg, "code-1", "verifier-1", ep, now)
		if calls.Load() != 1 {
			t.Fatalf("status=%d exchange: expected 1 HTTP call (no AuthStyle probe retry), got %d", status, calls.Load())
		}
		var fe *fault.Error
		if !errors.As(err, &fe) || strings.Contains(fe.Message, "fixture-secret-body") {
			t.Fatalf("status=%d exchange: unexpected error %v", status, err)
		}

		calls.Store(0)
		_, err = RefreshToken(context.Background(), httpClient, cfg, "refresh-1", ep, now)
		if calls.Load() != 1 {
			t.Fatalf("status=%d refresh: expected 1 HTTP call (no AuthStyle probe retry), got %d", status, calls.Load())
		}
		if !errors.As(err, &fe) || strings.Contains(fe.Message, "fixture-secret-body") {
			t.Fatalf("status=%d refresh: unexpected error %v", status, err)
		}
	}
}

func TestNewHTTPClientNegotiatesProtocol(t *testing.T) {
	for _, tc := range []struct {
		name        string
		enableHTTP2 bool
		nextProtos  []string
		wantProto   string
	}{
		{name: "HTTP2", enableHTTP2: true, nextProtos: []string{"h2", "http/1.1"}, wantProto: "HTTP/2.0"},
		{name: "HTTP1Fallback", nextProtos: []string{"http/1.1"}, wantProto: "HTTP/1.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protoCh := make(chan string, 1)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				protoCh <- r.Proto
				w.WriteHeader(http.StatusNoContent)
			}))
			server.EnableHTTP2 = tc.enableHTTP2
			server.TLS = &tls.Config{NextProtos: tc.nextProtos}
			server.StartTLS()
			defer server.Close()

			client := NewHTTPClient(5 * time.Second)
			client.Transport.(*http.Transport).TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			defer client.CloseIdleConnections()

			resp, err := client.Get(server.URL)
			if err != nil {
				t.Fatalf("GET failed: %v", err)
			}
			_ = resp.Body.Close()

			if got := <-protoCh; got != tc.wantProto || resp.Proto != tc.wantProto {
				t.Fatalf("expected %s, got server=%q client=%q", tc.wantProto, got, resp.Proto)
			}
		})
	}
}

func TestTokenScopePresenceAndPercentEncodeSegment(t *testing.T) {
	now := time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)
	ep := OAuthTokenEndpoint{
		ProviderType:   "google_drive",
		Service:        "google_drive authorization service",
		UnavailableMsg: "Google authorization service is unavailable",
	}
	cfg := NewOAuthConfig("client-id", "client-secret", "http://localhost/cb", "https://example.test/auth", "https://example.test/token", []string{"scope-a"})

	cases := []struct {
		name        string
		body        string
		wantErr     bool
		wantPresent bool
		wantScope   string
	}{
		{
			name:        "omitted scope",
			body:        `{"access_token":"a","refresh_token":"r","expires_in":3600}`,
			wantPresent: false,
		},
		{
			name:        "explicit empty scope",
			body:        `{"access_token":"a","refresh_token":"r","expires_in":3600,"scope":""}`,
			wantPresent: true,
			wantScope:   "",
		},
		{
			name:        "explicit non-empty scope",
			body:        `{"access_token":"a","refresh_token":"r","expires_in":3600,"scope":"scope-a"}`,
			wantPresent: true,
			wantScope:   "scope-a",
		},
		{
			name:    "non-string scope rejected",
			body:    `{"access_token":"a","refresh_token":"r","expires_in":3600,"scope":123}`,
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(tc.body)),
					}, nil
				}),
			}
			tok, err := ExchangeCode(context.Background(), httpClient, cfg, "code-1", "verifier-1", ep, now)
			if tc.wantErr {
				var fe *fault.Error
				if !errors.As(err, &fe) || fe.Code != fault.Provider {
					t.Fatalf("expected PROVIDER_ERROR, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tok.ScopePresent != tc.wantPresent || tok.Scope != tc.wantScope {
				t.Fatalf("got present=%v scope=%q, want present=%v scope=%q", tok.ScopePresent, tok.Scope, tc.wantPresent, tc.wantScope)
			}
		})
	}

	if got := PercentEncodeSegment("doc/?a b~-._!"); got != "doc%2F%3Fa%20b~-._%21" {
		t.Fatalf("PercentEncodeSegment unexpected output: %q", got)
	}
}
