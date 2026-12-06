package googledrive_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/googledrive"
)

const (
	testRedirectURI  = "http://localhost:8000/auth/storage/callback"
	testClientSecret = "fixture-client-secret"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type stepClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []clockWaiter
	waited  chan time.Duration
}

type clockWaiter struct {
	deadline time.Time
	ch       chan struct{}
}

func newStepClock(t time.Time) *stepClock {
	return &stepClock{
		now:    t.UTC(),
		waited: make(chan time.Duration, 64),
	}
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	c.mu.Lock()
	deadline := c.now.Add(d)
	ch := make(chan struct{})
	c.waiters = append(c.waiters, clockWaiter{deadline: deadline, ch: ch})
	c.mu.Unlock()

	c.waited <- d

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var remaining []clockWaiter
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

func (c *stepClock) NextWait(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-c.waited:
		return d
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cooldown sleep")
		return 0
	}
}

type instantClock struct {
	mu  sync.Mutex
	now time.Time
}

func newInstantClock(t time.Time) *instantClock { return &instantClock{now: t.UTC()} }
func (c *instantClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *instantClock) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func jsonResp(status int, payload any) *http.Response {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

func textResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"text/plain"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func tokenPayload(overrides map[string]any) map[string]any {
	m := map[string]any{
		"access_token":  "fixture-access",
		"refresh_token": "fixture-refresh",
		"expires_in":    3600,
		"scope":         googledrive.Scope,
	}
	for k, v := range overrides {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	return m
}

func defaultGoogleAuthResponse(r *http.Request) (*http.Response, error) {
	if r.URL.String() == googledrive.TokenURL {
		return jsonResp(http.StatusOK, tokenPayload(nil)), nil
	}
	if strings.HasPrefix(r.URL.String(), googledrive.AboutURL) {
		return jsonResp(http.StatusOK, map[string]any{
			"user": map[string]any{
				"permissionId": "account-a",
				"displayName":  "Test User",
				"emailAddress": "test@example.com",
			},
		}), nil
	}
	return textResp(http.StatusNotFound, "not found"), nil
}

func TestGoogleAuthRequiresBothClientCredentials(t *testing.T) {
	cases := []struct {
		name  string
		state map[string]string
	}{
		{"missing_secret", map[string]string{"client_id": "fixture-client"}},
		{"missing_client_id", map[string]string{"client_secret": testClientSecret}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := googledrive.NewAuthService(testRedirectURI, tc.state, googledrive.AuthOptions{})
			if svc.Status().Configured {
				t.Fatalf("expected configured=false for %s", tc.name)
			}
			_, err := svc.BuildAuthorizationURL(testRedirectURI, "state-1", "verifier-1")
			if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation {
				t.Fatalf("expected VALIDATION_ERROR, got %v", err)
			}
		})
	}
}

func TestGoogleAuthURLAndExchangeVerifyPKCEAndProfile(t *testing.T) {
	const verifier = "fixture-pkce-verifier-012345678901234567890123"
	var startQuery url.Values
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == googledrive.TokenURL {
				raw, _ := io.ReadAll(r.Body)
				form, err := url.ParseQuery(string(raw))
				if err != nil {
					t.Fatalf("parse token form: %v", err)
				}
				if form.Get("client_id") != "fixture-client" ||
					form.Get("client_secret") != testClientSecret ||
					form.Get("redirect_uri") != testRedirectURI ||
					form.Get("code") != "fixture-code" {
					t.Fatalf("unexpected token form: %v", form)
				}
				sum := sha256.Sum256([]byte(form.Get("code_verifier")))
				challenge := base64.RawURLEncoding.EncodeToString(sum[:])
				if startQuery.Get("code_challenge") != challenge {
					t.Fatalf("PKCE challenge mismatch: got %q want %q", startQuery.Get("code_challenge"), challenge)
				}
			} else {
				if r.Header.Get("Authorization") != "Bearer fixture-access" {
					t.Fatalf("unexpected Authorization header: %q", r.Header.Get("Authorization"))
				}
				if r.URL.Query().Get("fields") != "user(permissionId,displayName,emailAddress)" {
					t.Fatalf("unexpected about fields: %q", r.URL.Query().Get("fields"))
				}
			}
			return defaultGoogleAuthResponse(r)
		}),
	}

	svc := googledrive.NewAuthService(testRedirectURI, map[string]string{
		"client_id":     "fixture-client",
		"client_secret": testClientSecret,
	}, googledrive.AuthOptions{HTTPClient: httpClient})

	authURL, err := svc.BuildAuthorizationURL(testRedirectURI, "fixture-state", verifier)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(authURL, testClientSecret) {
		t.Fatal("authorization URL must never contain client_secret")
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	startQuery = parsed.Query()
	if startQuery.Get("scope") != googledrive.Scope ||
		startQuery.Get("access_type") != "offline" ||
		startQuery.Get("code_challenge_method") != "S256" ||
		startQuery.Get("prompt") != "consent select_account" ||
		startQuery.Get("state") != "fixture-state" {
		t.Fatalf("unexpected authorization query: %v", startQuery)
	}

	tokens, profile, err := svc.ExchangeAndLoadProfile(t.Context(), "fixture-code", verifier, testRedirectURI)
	if err != nil {
		t.Fatal(err)
	}
	if tokens.AccessToken != "fixture-access" || tokens.RefreshToken != "fixture-refresh" || tokens.Scope != googledrive.Scope {
		t.Fatalf("unexpected tokens: %+v", tokens)
	}
	if profile.ID != "account-a" || profile.Email == nil || *profile.Email != "test@example.com" ||
		profile.DisplayName == nil || *profile.DisplayName != "Test User" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	if svc.Status().Connected {
		t.Fatal("ExchangeAndLoadProfile must not mutate in-memory state")
	}
}

func TestGoogleExchangeRejectsIncompleteOrDeniedGrantWithoutLeakingSecret(t *testing.T) {
	failures := []struct {
		name     string
		wantCode fault.Code
		calls    []string
	}{
		{"no_scope", fault.Authentication, []string{"POST"}},
		{"wrong_scope", fault.Authentication, []string{"POST"}},
		{"no_refresh", fault.Provider, []string{"POST"}},
		{"invalid_client", fault.Authentication, []string{"POST"}},
		{"token_throttled", fault.RateLimit, []string{"POST"}},
		{"token_unavailable", fault.Provider, []string{"POST"}},
		{"invalid_token_data", fault.Provider, []string{"POST"}},
		{"no_identity", fault.Provider, []string{"POST", "GET"}},
		{"denied_identity", fault.Authentication, []string{"POST", "GET"}},
		{"profile_throttled", fault.RateLimit, []string{"POST", "GET"}},
		{"profile_unavailable", fault.Provider, []string{"POST", "GET"}},
		{"profile_timeout", fault.Provider, []string{"POST", "GET"}},
	}

	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls = append(calls, r.Method)
					if r.URL.String() == googledrive.TokenURL {
						switch tc.name {
						case "invalid_client":
							return jsonResp(http.StatusBadRequest, map[string]any{"error": "invalid_client", "error_description": testClientSecret}), nil
						case "token_throttled":
							return textResp(http.StatusTooManyRequests, testClientSecret), nil
						case "token_unavailable":
							return textResp(http.StatusServiceUnavailable, testClientSecret), nil
						case "invalid_token_data":
							return textResp(http.StatusOK, testClientSecret), nil
						case "no_scope":
							return jsonResp(http.StatusOK, tokenPayload(map[string]any{"scope": nil})), nil
						case "wrong_scope":
							return jsonResp(http.StatusOK, tokenPayload(map[string]any{"scope": googledrive.Scope + ".readonly"})), nil
						case "no_refresh":
							return jsonResp(http.StatusOK, tokenPayload(map[string]any{"refresh_token": nil})), nil
						default:
							return jsonResp(http.StatusOK, tokenPayload(nil)), nil
						}
					}
					switch tc.name {
					case "no_identity":
						return jsonResp(http.StatusOK, map[string]any{"user": map[string]any{"displayName": "Test User"}}), nil
					case "denied_identity":
						return jsonResp(http.StatusForbidden, map[string]any{"error": map[string]any{"message": testClientSecret}}), nil
					case "profile_throttled":
						return textResp(http.StatusTooManyRequests, testClientSecret), nil
					case "profile_unavailable":
						return textResp(http.StatusServiceUnavailable, testClientSecret), nil
					case "profile_timeout":
						return nil, errors.New(testClientSecret)
					default:
						return defaultGoogleAuthResponse(r)
					}
				}),
			}

			svc := googledrive.NewAuthService(testRedirectURI, map[string]string{
				"client_id":     "fixture-client",
				"client_secret": testClientSecret,
			}, googledrive.AuthOptions{HTTPClient: httpClient})

			_, _, err := svc.ExchangeAndLoadProfile(t.Context(), "fixture-code", "verifier-1", testRedirectURI)
			fe, ok := errors.AsType[*fault.Error](err)
			if !ok || fe.Code != tc.wantCode {
				t.Fatalf("expected fault %s, got %v", tc.wantCode, err)
			}
			if strings.Contains(fe.Message, testClientSecret) {
				t.Fatalf("error message leaked client secret: %q", fe.Message)
			}
			if !slices.Equal(calls, tc.calls) {
				t.Fatalf("HTTP calls=%v, want %v", calls, tc.calls)
			}
		})
	}
}

func TestGoogleRefreshRetainsOrRotatesAndClassifiesErrors(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		name := "retain"
		if rotate {
			name = "rotate"
		}
		t.Run(name, func(t *testing.T) {
			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					raw, _ := io.ReadAll(r.Body)
					form, _ := url.ParseQuery(string(raw))
					if form.Get("grant_type") != "refresh_token" ||
						form.Get("refresh_token") != "fixture-refresh" ||
						form.Get("client_id") != "fixture-client" ||
						form.Get("client_secret") != testClientSecret {
						t.Fatalf("unexpected refresh form: %v", form)
					}
					payload := map[string]any{"access_token": "refreshed-access", "expires_in": 3600}
					if rotate {
						payload["refresh_token"] = "rotated-refresh"
					}
					return jsonResp(http.StatusOK, payload), nil
				}),
			}
			svc := googledrive.NewAuthService(testRedirectURI, map[string]string{
				"client_id":     "fixture-client",
				"client_secret": testClientSecret,
			}, googledrive.AuthOptions{HTTPClient: httpClient})

			tokens, err := svc.RefreshTokens(t.Context(), "fixture-refresh", googledrive.Scope)
			if err != nil {
				t.Fatal(err)
			}
			wantRefresh := "fixture-refresh"
			if rotate {
				wantRefresh = "rotated-refresh"
			}
			if tokens.AccessToken != "refreshed-access" || tokens.RefreshToken != wantRefresh || tokens.Scope != googledrive.Scope {
				t.Fatalf("unexpected refreshed tokens: %+v", tokens)
			}
		})
	}

	errorCases := []struct {
		name     string
		failure  any
		wantCode fault.Code
	}{
		{"scope_downgrade", "scope", fault.Authentication},
		{"http_400", http.StatusBadRequest, fault.Authentication},
		{"http_401", http.StatusUnauthorized, fault.Authentication},
		{"http_403", http.StatusForbidden, fault.Authentication},
		{"http_429", http.StatusTooManyRequests, fault.RateLimit},
		{"http_503", http.StatusServiceUnavailable, fault.Provider},
		{"http_408", http.StatusRequestTimeout, fault.Provider},
		{"timeout", "timeout", fault.Provider},
		{"malformed", "malformed", fault.Provider},
		{"missing_access", "missing_access", fault.Provider},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					switch v := tc.failure.(type) {
					case int:
						return textResp(v, testClientSecret), nil
					case string:
						switch v {
						case "timeout":
							return nil, errors.New(testClientSecret)
						case "malformed":
							return textResp(http.StatusOK, testClientSecret), nil
						case "missing_access":
							return jsonResp(http.StatusOK, map[string]any{"expires_in": 3600}), nil
						case "scope":
							return jsonResp(http.StatusOK, tokenPayload(map[string]any{"scope": googledrive.Scope + ".readonly"})), nil
						}
					}
					return nil, errors.New("unexpected case")
				}),
			}
			svc := googledrive.NewAuthService(testRedirectURI, map[string]string{
				"client_id":     "fixture-client",
				"client_secret": testClientSecret,
			}, googledrive.AuthOptions{HTTPClient: httpClient})

			_, err := svc.RefreshTokens(t.Context(), "fixture-refresh", googledrive.Scope)
			fe, ok := errors.AsType[*fault.Error](err)
			if !ok || fe.Code != tc.wantCode {
				t.Fatalf("expected %s, got %v", tc.wantCode, err)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected 1 refresh call, got %d", calls.Load())
			}
			if strings.Contains(fe.Message, testClientSecret) {
				t.Fatalf("secret leaked in error message: %q", fe.Message)
			}
		})
	}
}
