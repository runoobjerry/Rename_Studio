package googledrive_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/googledrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/local"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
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
func (c *instantClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type failingRepo struct {
	inner storage.Repository
	mu    sync.Mutex
	fail  bool
}

func (r *failingRepo) Load() (*storage.State, error) { return r.inner.Load() }

func (r *failingRepo) Save(state storage.State) error {
	r.mu.Lock()
	fail := r.fail
	r.mu.Unlock()
	if fail {
		return &fault.Error{Code: fault.Provider, Message: "Disk unavailable"}
	}
	return r.inner.Save(state)
}

func (r *failingRepo) SetFail(v bool) {
	r.mu.Lock()
	r.fail = v
	r.mu.Unlock()
}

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

type authTestEnv struct {
	t         *testing.T
	tmpDir    string
	statePath string
	repo      *failingRepo
	clock     *instantClock
	handler   func(*http.Request) (*http.Response, error)
	handlerMu sync.RWMutex
	mgr       *storage.Manager
}

func newAuthTestEnv(t *testing.T) *authTestEnv {
	t.Helper()
	tmp := t.TempDir()
	statePath := filepath.Join(tmp, "settings.json")
	env := &authTestEnv{
		t:         t,
		tmpDir:    tmp,
		statePath: statePath,
		repo:      &failingRepo{inner: statefile.New(statePath, nil)},
		clock:     newInstantClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC)),
		handler:   defaultGoogleAuthResponse,
	}
	env.mgr = env.bootstrap()
	t.Cleanup(func() {
		if env.mgr != nil {
			_ = env.mgr.Close(context.Background())
		}
	})
	return env
}

func (e *authTestEnv) setHandler(fn func(*http.Request) (*http.Response, error)) {
	e.handlerMu.Lock()
	e.handler = fn
	e.handlerMu.Unlock()
}

func (e *authTestEnv) httpClient() *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			e.handlerMu.RLock()
			fn := e.handler
			e.handlerMu.RUnlock()
			return fn(r)
		}),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (e *authTestEnv) bootstrap() *storage.Manager {
	e.t.Helper()
	defs := []storage.ProviderDefinition{
		local.Definition(storage.ProviderInfo{
			ProviderType: "local",
			Locations:    []string{"root", "path", "id"},
			CanRename:    true,
			LocalPicker:  true,
		}),
		googledrive.Definition(storage.ProviderInfo{
			ProviderType:      "google_drive",
			Locations:         []string{"root", "id"},
			CanRename:         true,
			BrowserAuth:       true,
			BrowserNavigation: strPtr("google_drive_my_drive"),
		}, googledrive.DefinitionOptions{
			RedirectURI: testRedirectURI,
			HTTPClient:  e.httpClient(),
			Clock:       e.clock,
		}),
	}
	reg, err := storage.NewRegistry(defs)
	if err != nil {
		e.t.Fatal(err)
	}
	mgr, err := storage.Bootstrap(reg, e.repo, filepath.Join(e.tmpDir, "files"), storage.ManagerOptions{
		Now: e.clock.Now,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return mgr
}

func (e *authTestEnv) createGoogleConnection(clientID string) (string, storage.AuthService) {
	e.t.Helper()
	secret := testClientSecret
	info, err := e.mgr.Create(storage.CreateRequest{
		ProviderType: "google_drive",
		Name:         "Google account",
		Config:       map[string]any{"client_id": clientID},
		ClientSecret: &secret,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	auth, err := e.mgr.Auth(info.StorageID, true)
	if err != nil {
		e.t.Fatal(err)
	}
	return info.StorageID, auth
}

func authorizeViaService(ctx context.Context, auth storage.AuthService) error {
	started, err := auth.StartAuthorization("")
	if err != nil {
		return err
	}
	parsed, err := url.Parse(started.AuthorizationURL)
	if err != nil {
		return err
	}
	return auth.FinishAuthorization(ctx, "fixture-code", parsed.Query().Get("state"))
}

func strPtr(s string) *string { return &s }

func TestGoogleAuthRequiresBothClientCredentials(t *testing.T) {
	env := newAuthTestEnv(t)
	secret := testClientSecret

	cases := []struct {
		name   string
		config map[string]any
		secret *string
	}{
		{"missing_secret", map[string]any{"client_id": "fixture-client"}, nil},
		{"missing_client_id", map[string]any{}, &secret},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, err := env.mgr.Create(storage.CreateRequest{
				ProviderType: "google_drive",
				Name:         "Draft",
				Config:       tc.config,
				ClientSecret: tc.secret,
			})
			if err != nil {
				t.Fatal(err)
			}
			auth, err := env.mgr.Auth(info.StorageID, true)
			if err != nil {
				t.Fatal(err)
			}
			if auth.Status().Configured {
				t.Fatalf("expected configured=false for %s", tc.name)
			}
			_, err = env.mgr.StartAuthorization(info.StorageID, testRedirectURI)
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != fault.Validation {
				t.Fatalf("expected VALIDATION_ERROR, got %v", err)
			}
		})
	}
}

func TestGoogleCallbackVerifiesPKCEIdentityAndOmitsAccessTokenOnDisk(t *testing.T) {
	env := newAuthTestEnv(t)
	storageID, auth := env.createGoogleConnection("fixture-client")

	var startQuery url.Values
	env.setHandler(func(r *http.Request) (*http.Response, error) {
		if auth.Status().Connected {
			t.Error("account must not be connected before commit")
		}
		rec, err := env.mgr.Record(storageID)
		if err != nil || !reflect.DeepEqual(rec.Credentials, map[string]string{"client_secret": testClientSecret}) {
			t.Errorf("unexpected credentials before commit: %+v %v", rec.Credentials, err)
		}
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
	})

	previous, err := env.mgr.StartAuthorization(storageID, testRedirectURI)
	if err != nil {
		t.Fatal(err)
	}
	started, err := env.mgr.StartAuthorization(storageID, testRedirectURI)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(started.AuthorizationURL, testClientSecret) {
		t.Fatal("authorization URL must never contain client_secret")
	}
	parsed, err := url.Parse(started.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	startQuery = parsed.Query()
	if startQuery.Get("scope") != googledrive.Scope ||
		startQuery.Get("access_type") != "offline" ||
		startQuery.Get("code_challenge_method") != "S256" ||
		startQuery.Get("prompt") != "consent select_account" {
		t.Fatalf("unexpected authorization query: %v", startQuery)
	}

	// Call the service directly so the manager's state check cannot mask a regression.
	var fe *fault.Error
	if err := auth.FinishAuthorization(context.Background(), "fixture-code", previous.State); !errors.As(err, &fe) || fe.Code != fault.Authentication {
		t.Fatalf("replaced authorization state should be rejected, got %v", err)
	}
	gotID, err := env.mgr.FinishAuthorization(context.Background(), "fixture-code", started.State, "")
	if err != nil || gotID != storageID {
		t.Fatalf("FinishAuthorization failed: id=%q err=%v", gotID, err)
	}
	// Replay of the same state must fail.
	if _, err := env.mgr.FinishAuthorization(context.Background(), "fixture-code", started.State, ""); err == nil {
		t.Fatal("replayed state should fail")
	}

	st := auth.Status()
	if !st.Connected || st.AccountID == nil || *st.AccountID != "account-a" ||
		st.AccountEmail == nil || *st.AccountEmail != "test@example.com" {
		t.Fatalf("unexpected status: %+v", st)
	}

	diskBytes, err := os.ReadFile(env.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskBytes), "fixture-access") {
		t.Fatal("access token must never be persisted to disk")
	}
	rec, err := env.mgr.Record(storageID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Credentials["refresh_token"] != "fixture-refresh" || rec.Credentials["client_secret"] != testClientSecret {
		t.Fatalf("unexpected persisted credentials: %v", rec.Credentials)
	}
}

func TestGoogleIncompleteOrRejectedGrantNeverConnects(t *testing.T) {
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

	for _, existingAccount := range []bool{false, true} {
		for _, tc := range failures {
			name := tc.name
			if existingAccount {
				name = "existing_" + name
			}
			t.Run(name, func(t *testing.T) {
				env := newAuthTestEnv(t)
				storageID, auth := env.createGoogleConnection("fixture-client")
				if existingAccount {
					if err := authorizeViaService(context.Background(), auth); err != nil {
						t.Fatal(err)
					}
				}
				beforeRec, err := env.mgr.Record(storageID)
				if err != nil {
					t.Fatal(err)
				}
				beforeDisk, err := os.ReadFile(env.statePath)
				if err != nil {
					t.Fatal(err)
				}

				var calls []string
				env.setHandler(func(r *http.Request) (*http.Response, error) {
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
				})

				err = authorizeViaService(context.Background(), auth)
				var fe *fault.Error
				if !errors.As(err, &fe) || fe.Code != tc.wantCode {
					t.Fatalf("expected fault %s, got %v", tc.wantCode, err)
				}
				if strings.Contains(fe.Message, testClientSecret) {
					t.Fatalf("error message leaked client secret: %q", fe.Message)
				}
				st := auth.Status()
				if st.Connected != existingAccount {
					t.Fatalf("connected=%v, want %v", st.Connected, existingAccount)
				}
				if existingAccount && (st.AccountID == nil || *st.AccountID != "account-a") {
					t.Fatalf("existing account lost: %+v", st)
				}
				afterRec, err := env.mgr.Record(storageID)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(afterRec, beforeRec) {
					t.Fatalf("record mutated on failed grant: got %+v want %+v", afterRec, beforeRec)
				}
				afterDisk, err := os.ReadFile(env.statePath)
				if err != nil {
					t.Fatal(err)
				}
				if string(afterDisk) != string(beforeDisk) {
					t.Fatal("state file mutated on failed grant")
				}
				if !reflect.DeepEqual(calls, tc.calls) {
					t.Fatalf("HTTP calls=%v, want %v", calls, tc.calls)
				}
			})
		}
	}
}

func TestGoogleRestartRefreshRetainsOrRotatesSingleFlightWithoutRevisionChange(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		name := "retain"
		if rotate {
			name = "rotate"
		}
		t.Run(name, func(t *testing.T) {
			env := newAuthTestEnv(t)
			storageID, auth := env.createGoogleConnection("fixture-client")
			if err := authorizeViaService(context.Background(), auth); err != nil {
				t.Fatal(err)
			}
			revBefore, err := env.mgr.Revision(storageID)
			if err != nil {
				t.Fatal(err)
			}

			// Simulate process restart by bootstrapping a fresh Manager over the same state file.
			restarted := env.bootstrap()
			defer func() { _ = restarted.Close(context.Background()) }()
			restored, err := restarted.Auth(storageID, true)
			if err != nil {
				t.Fatal(err)
			}
			if st := restored.Status(); !st.Connected || st.AccountID == nil || *st.AccountID != "account-a" {
				t.Fatalf("unexpected restored status: %+v", st)
			}

			var calls atomic.Int32
			startedCh := make(chan struct{}, 1)
			releaseCh := make(chan struct{})
			env.setHandler(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != googledrive.TokenURL {
					t.Fatalf("unexpected URL %s", r.URL)
				}
				raw, _ := io.ReadAll(r.Body)
				form, _ := url.ParseQuery(string(raw))
				if form.Get("grant_type") != "refresh_token" ||
					form.Get("refresh_token") != "fixture-refresh" ||
					form.Get("client_id") != "fixture-client" ||
					form.Get("client_secret") != testClientSecret {
					t.Fatalf("unexpected refresh form: %v", form)
				}
				if calls.Add(1) == 1 {
					startedCh <- struct{}{}
					<-releaseCh
				}
				// Google need not return scope or another refresh_token on refresh.
				payload := map[string]any{"access_token": "refreshed-access", "expires_in": 3600}
				if rotate {
					payload["refresh_token"] = "rotated-refresh"
				}
				return jsonResp(http.StatusOK, payload), nil
			})

			results := make([]string, 2)
			errs := make([]error, 2)
			var wg sync.WaitGroup
			for i := range 2 {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					results[idx], errs[idx] = restored.AccessToken(context.Background(), false)
				}(i)
			}
			<-startedCh
			close(releaseCh)
			wg.Wait()

			if errs[0] != nil || errs[1] != nil || results[0] != "refreshed-access" || results[1] != "refreshed-access" {
				t.Fatalf("concurrent refresh failed: results=%v errs=%v", results, errs)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected single-flight refresh (1 call), got %d", calls.Load())
			}

			rec, err := restarted.Record(storageID)
			if err != nil {
				t.Fatal(err)
			}
			if rec.Revision != revBefore {
				t.Fatalf("refresh changed revision: got %d want %d", rec.Revision, revBefore)
			}
			wantRefresh := "fixture-refresh"
			if rotate {
				wantRefresh = "rotated-refresh"
			}
			if rec.Credentials["refresh_token"] != wantRefresh || rec.Credentials["client_secret"] != testClientSecret {
				t.Fatalf("unexpected credentials after refresh: %v", rec.Credentials)
			}
			diskText, err := os.ReadFile(env.statePath)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(diskText), "refreshed-access") {
				t.Fatal("refreshed access token leaked to disk")
			}
		})
	}
}

func TestGoogleRefreshRevocationVsServiceFailure(t *testing.T) {
	cases := []struct {
		name      string
		failure   any
		wantCode  fault.Code
		connected bool
	}{
		{"scope_downgrade", "scope", fault.Authentication, false},
		{"http_400", http.StatusBadRequest, fault.Authentication, false},
		{"http_401", http.StatusUnauthorized, fault.Authentication, false},
		{"http_403", http.StatusForbidden, fault.Authentication, false},
		{"http_429", http.StatusTooManyRequests, fault.RateLimit, true},
		{"http_503", http.StatusServiceUnavailable, fault.Provider, true},
		{"http_408", http.StatusRequestTimeout, fault.Provider, true},
		{"timeout", "timeout", fault.Provider, true},
		{"malformed", "malformed", fault.Provider, true},
		{"missing_access", "missing_access", fault.Provider, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newAuthTestEnv(t)
			storageID, auth := env.createGoogleConnection("fixture-client")
			if err := authorizeViaService(context.Background(), auth); err != nil {
				t.Fatal(err)
			}
			beforeRec, err := env.mgr.Record(storageID)
			if err != nil {
				t.Fatal(err)
			}
			beforeDisk, err := os.ReadFile(env.statePath)
			if err != nil {
				t.Fatal(err)
			}

			var calls atomic.Int32
			env.setHandler(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				if r.URL.String() != googledrive.TokenURL {
					t.Fatalf("unexpected URL %s", r.URL)
				}
				switch v := tc.failure.(type) {
				case int:
					// Plain non-JSON error body with secret text to verify redaction and status classification.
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
			})

			_, err = auth.AccessToken(context.Background(), true)
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != tc.wantCode {
				t.Fatalf("expected %s, got %v", tc.wantCode, err)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected 1 refresh call, got %d", calls.Load())
			}
			if strings.Contains(fe.Message, testClientSecret) {
				t.Fatalf("secret leaked in error message: %q", fe.Message)
			}
			if auth.Status().Connected != tc.connected {
				t.Fatalf("connected=%v, want %v", auth.Status().Connected, tc.connected)
			}
			afterRec, err := env.mgr.Record(storageID)
			if err != nil {
				t.Fatal(err)
			}
			_, hasRefresh := afterRec.Credentials["refresh_token"]
			if hasRefresh != tc.connected {
				t.Fatalf("hasRefresh=%v, want %v", hasRefresh, tc.connected)
			}
			wantRev := beforeRec.Revision
			if !tc.connected {
				wantRev++
			}
			if afterRec.Revision != wantRev {
				t.Fatalf("revision=%d, want %d", afterRec.Revision, wantRev)
			}
			if tc.connected {
				if !reflect.DeepEqual(afterRec, beforeRec) {
					t.Fatalf("service failure mutated record: %+v vs %+v", afterRec, beforeRec)
				}
				afterDisk, _ := os.ReadFile(env.statePath)
				if string(afterDisk) != string(beforeDisk) {
					t.Fatal("service failure mutated state file")
				}
			} else if !reflect.DeepEqual(afterRec.Credentials, map[string]string{"client_secret": testClientSecret}) {
				t.Fatalf("revoked google credentials should keep only client_secret, got %v", afterRec.Credentials)
			}
		})
	}
}

func TestGoogleClientEditsInvalidateAuthButNameEditsPreserveIt(t *testing.T) {
	for _, field := range []string{"client_id", "client_secret"} {
		t.Run(field, func(t *testing.T) {
			env := newAuthTestEnv(t)
			storageID, auth := env.createGoogleConnection("fixture-client")
			if err := authorizeViaService(context.Background(), auth); err != nil {
				t.Fatal(err)
			}
			rev, err := env.mgr.Revision(storageID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := env.mgr.UpdateAppSettings(storage.AppSettingsPatch{
				CloudDefaultLocsSet: true,
				CloudDefaultLocations: map[string]*storage.CloudDefaultLocation{
					storageID: {AccountID: "account-a", Location: storage.RootLocation()},
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Name-only or identical client_secret edit preserves revision and session.
			sameSecret := testClientSecret
			if _, err := env.mgr.Update(storageID, storage.UpdateRequest{
				Name:         strPtr("Renamed connection"),
				ClientSecret: &sameSecret,
			}); err != nil {
				t.Fatal(err)
			}
			if curRev, _ := env.mgr.Revision(storageID); curRev != rev || !auth.Status().Connected {
				t.Fatalf("name edit invalidated session: rev=%d want=%d connected=%v", curRev, rev, auth.Status().Connected)
			}

			var patch storage.UpdateRequest
			wantSecret := testClientSecret
			if field == "client_id" {
				patch.Config = map[string]any{"client_id": "replacement-client"}
			} else {
				wantSecret = "replacement-secret"
				patch.ClientSecret = &wantSecret
			}
			if _, err := env.mgr.Update(storageID, patch); err != nil {
				t.Fatal(err)
			}

			curRec, err := env.mgr.Record(storageID)
			if err != nil {
				t.Fatal(err)
			}
			if curRec.Revision != rev+1 {
				t.Fatalf("expected revision %d, got %d", rev+1, curRec.Revision)
			}
			if !reflect.DeepEqual(curRec.Credentials, map[string]string{"client_secret": wantSecret}) {
				t.Fatalf("unexpected credentials after edit: %v", curRec.Credentials)
			}
			if _, exists := env.mgr.AppSettings().Preferences.CloudDefaultLocations[storageID]; exists {
				t.Fatal("cloud default location should be cleared after credential change")
			}
			newAuth, err := env.mgr.Auth(storageID, true)
			if err != nil {
				t.Fatal(err)
			}
			if newAuth.Status().Connected {
				t.Fatal("new auth instance must not be connected")
			}
			if _, err := env.mgr.AcquireExecution(storageID, rev); err == nil {
				t.Fatal("old revision execution must be rejected")
			}
			var fe *fault.Error
			if err := auth.Disconnect(); !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
				t.Fatalf("stale auth disconnect should return STORAGE_CONNECTION_CHANGED, got %v", err)
			}
		})
	}
}

func TestGoogleSaveFailurePreservesCommittedSessionAndConfiguration(t *testing.T) {
	env := newAuthTestEnv(t)
	storageID, auth := env.createGoogleConnection("fixture-client")
	if err := authorizeViaService(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	beforeRec, _ := env.mgr.Record(storageID)
	beforeDisk, _ := os.ReadFile(env.statePath)

	env.repo.SetFail(true)
	replacement := "replacement-secret"
	if _, err := env.mgr.Update(storageID, storage.UpdateRequest{ClientSecret: &replacement}); err == nil {
		t.Fatal("expected update failure")
	}
	if err := auth.Disconnect(); err == nil {
		t.Fatal("expected disconnect failure")
	}
	if _, err := auth.AccessToken(context.Background(), true); err == nil {
		t.Fatal("expected refresh failure")
	}

	if !auth.Status().Connected {
		t.Fatal("session should remain connected after save failures")
	}
	afterRec, _ := env.mgr.Record(storageID)
	if !reflect.DeepEqual(afterRec, beforeRec) {
		t.Fatalf("record mutated on save failure: %+v vs %+v", afterRec, beforeRec)
	}
	afterDisk, _ := os.ReadFile(env.statePath)
	if string(afterDisk) != string(beforeDisk) {
		t.Fatal("disk file mutated on save failure")
	}
}

func TestGoogleCallbackSaveFailureNeverPublishesUncommittedTokens(t *testing.T) {
	env := newAuthTestEnv(t)
	storageID, auth := env.createGoogleConnection("fixture-client")
	started, err := auth.StartAuthorization("")
	if err != nil {
		t.Fatal(err)
	}
	beforeRec, _ := env.mgr.Record(storageID)
	beforeDisk, _ := os.ReadFile(env.statePath)

	env.repo.SetFail(true)
	var fe *fault.Error
	if err := auth.FinishAuthorization(context.Background(), "fixture-code", started.State); !errors.As(err, &fe) || fe.Code != fault.Provider {
		t.Fatalf("expected PROVIDER_ERROR on save failure, got %v", err)
	}
	if auth.Status().Connected {
		t.Fatal("uncommitted tokens must not be published")
	}
	afterRec, _ := env.mgr.Record(storageID)
	if !reflect.DeepEqual(afterRec, beforeRec) {
		t.Fatalf("record mutated: %+v", afterRec)
	}
	afterDisk, _ := os.ReadFile(env.statePath)
	if string(afterDisk) != string(beforeDisk) {
		t.Fatal("state file mutated")
	}
}

func TestGoogleLateCallbackCannotCommitAfterConnectionChanges(t *testing.T) {
	for _, change := range []string{"secret", "disconnect", "busy"} {
		t.Run(change, func(t *testing.T) {
			env := newAuthTestEnv(t)
			storageID, auth := env.createGoogleConnection("fixture-client")
			waiting := make(chan struct{})
			release := make(chan struct{})

			env.setHandler(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() == googledrive.TokenURL {
					close(waiting)
					<-release
				}
				return defaultGoogleAuthResponse(r)
			})

			errCh := make(chan error, 1)
			go func() {
				errCh <- authorizeViaService(context.Background(), auth)
			}()
			<-waiting

			switch change {
			case "busy":
				rev, _ := env.mgr.Revision(storageID)
				guard, err := env.mgr.AcquireExecution(storageID, rev)
				if err != nil {
					t.Fatal(err)
				}
				close(release)
				err = <-errCh
				guard.Release()
				var fe *fault.Error
				if !errors.As(err, &fe) || fe.Code != fault.StorageBusy {
					t.Fatalf("expected STORAGE_BUSY, got %v", err)
				}
			case "secret":
				repl := "replacement-secret"
				if _, err := env.mgr.Update(storageID, storage.UpdateRequest{ClientSecret: &repl}); err != nil {
					t.Fatal(err)
				}
				close(release)
				err := <-errCh
				var fe *fault.Error
				if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
					t.Fatalf("expected STORAGE_CONNECTION_CHANGED, got %v", err)
				}
			case "disconnect":
				if err := auth.Disconnect(); err != nil {
					t.Fatal(err)
				}
				close(release)
				err := <-errCh
				var fe *fault.Error
				if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
					t.Fatalf("expected STORAGE_CONNECTION_CHANGED, got %v", err)
				}
			}

			if auth.Status().Connected {
				t.Fatal("late callback must not leave auth connected")
			}
			rec, _ := env.mgr.Record(storageID)
			if _, ok := rec.Credentials["refresh_token"]; ok {
				t.Fatalf("late callback committed refresh_token: %v", rec.Credentials)
			}
		})
	}
}

func TestGoogleLateRefreshFailureCannotDisconnectNewLogin(t *testing.T) {
	env := newAuthTestEnv(t)
	storageID, auth := env.createGoogleConnection("fixture-client")
	if err := authorizeViaService(context.Background(), auth); err != nil {
		t.Fatal(err)
	}

	waiting := make(chan struct{})
	release := make(chan struct{})
	env.setHandler(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == googledrive.TokenURL {
			raw, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(raw))
			if form.Get("grant_type") == "refresh_token" {
				close(waiting)
				<-release
				return jsonResp(http.StatusBadRequest, map[string]any{"error": "invalid_grant"}), nil
			}
		}
		return defaultGoogleAuthResponse(r)
	})

	errCh := make(chan error, 1)
	go func() {
		_, err := auth.AccessToken(context.Background(), true)
		errCh <- err
	}()
	<-waiting

	// Complete a fresh authorization while the old refresh is still in flight.
	if err := authorizeViaService(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	revAfterLogin, err := env.mgr.Revision(storageID)
	if err != nil {
		t.Fatal(err)
	}
	close(release)

	err = <-errCh
	var fe *fault.Error
	if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
		t.Fatalf("expected STORAGE_CONNECTION_CHANGED from stale refresh failure, got %v", err)
	}
	if !auth.Status().Connected {
		t.Fatal("stale refresh failure disconnected new login")
	}
	if rev, _ := env.mgr.Revision(storageID); rev != revAfterLogin {
		t.Fatalf("revision changed after stale refresh failure: got %d want %d", rev, revAfterLogin)
	}
}

func TestGoogleConnectionsKeepIndependentIdentityAndDeleteResetCleanSecret(t *testing.T) {
	env := newAuthTestEnv(t)
	firstID, firstAuth := env.createGoogleConnection("client-a")
	secondID, secondAuth := env.createGoogleConnection("client-b")

	env.setHandler(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == googledrive.TokenURL {
			raw, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(raw))
			cid := form.Get("client_id")
			return jsonResp(http.StatusOK, tokenPayload(map[string]any{
				"access_token":  cid,
				"refresh_token": "refresh-" + cid,
			})), nil
		}
		cid := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return jsonResp(http.StatusOK, map[string]any{
			"user": map[string]any{"permissionId": "account-" + cid},
		}), nil
	})

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs[0] = authorizeViaService(context.Background(), firstAuth) }()
	go func() { defer wg.Done(); errs[1] = authorizeViaService(context.Background(), secondAuth) }()
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("parallel authorization failed: %v", errs)
	}

	if err := firstAuth.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if firstAuth.Status().Connected || !secondAuth.Status().Connected {
		t.Fatalf("disconnect affected sibling connection: first=%+v second=%+v", firstAuth.Status(), secondAuth.Status())
	}
	rec1, _ := env.mgr.Record(firstID)
	rec2, _ := env.mgr.Record(secondID)
	if !maps.Equal(rec1.Credentials, map[string]string{"client_secret": testClientSecret}) {
		t.Fatalf("unexpected first credentials: %v", rec1.Credentials)
	}
	if rec2.Credentials["refresh_token"] != "refresh-client-b" || secondAuth.Status().AccountID == nil || *secondAuth.Status().AccountID != "account-client-b" {
		t.Fatalf("unexpected second connection state: %v %+v", rec2.Credentials, secondAuth.Status())
	}

	for _, action := range []string{"delete", "reset"} {
		t.Run(action, func(t *testing.T) {
			sub := newAuthTestEnv(t)
			id, _ := sub.createGoogleConnection("client-x")
			if action == "delete" {
				if err := sub.mgr.Delete(id); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := sub.mgr.Reset(); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := sub.mgr.Record(id); err == nil {
				t.Fatalf("connection %s still present after %s", id, action)
			}
			diskBytes, err := os.ReadFile(sub.statePath)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(diskBytes), testClientSecret) {
				t.Fatalf("client_secret remained on disk after %s", action)
			}
		})
	}
}
