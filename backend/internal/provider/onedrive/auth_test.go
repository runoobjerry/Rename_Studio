package onedrive_test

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
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/onedrive"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/statefile"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/storage"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func newStepClock(t time.Time) *stepClock { return &stepClock{now: t.UTC()} }
func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *stepClock) Sleep(_ context.Context, _ time.Duration) error { return nil }
func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestAuthorizationURLUsesConsumersTenantStateAndPKCE(t *testing.T) {
	svc := onedrive.NewAuthService(
		"http://localhost:8000/auth/storage/callback",
		map[string]string{"client_id": "client-id"},
		nil,
		nil,
		onedrive.AuthOptions{},
	)
	start, err := svc.StartAuthorization("")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(start.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "login.microsoftonline.com" || parsed.Path != "/consumers/oauth2/v2.0/authorize" {
		t.Fatalf("unexpected authorize endpoint: %s", start.AuthorizationURL)
	}
	q := parsed.Query()
	if q.Get("client_id") != "client-id" ||
		q.Get("response_type") != "code" ||
		q.Get("response_mode") != "query" ||
		q.Get("scope") != onedrive.Scopes ||
		q.Get("redirect_uri") != "http://localhost:8000/auth/storage/callback" ||
		q.Get("prompt") != "select_account" ||
		q.Get("code_challenge_method") != "S256" ||
		q.Get("state") != start.State ||
		q.Get("state") == "" ||
		q.Get("code_challenge") == "" {
		t.Fatalf("unexpected authorize query params: %v", q)
	}
}

func TestAccountActionsOnlyDisconnectClearsCredentials(t *testing.T) {
	for _, action := range []string{"disconnect", "start_authorization"} {
		t.Run(action, func(t *testing.T) {
			var committedCfg map[string]any
			var committedCreds map[string]string
			persistCalled := false
			svc := onedrive.NewAuthService(
				"http://localhost:8000/auth/storage/callback",
				map[string]string{
					"client_id":     "client-id",
					"refresh_token": "fixture-token",
					"account_id":    "account-a",
				},
				func(cfg map[string]any, creds map[string]string, opts storage.AuthPersistOptions) error {
					persistCalled = true
					committedCfg = cfg
					committedCreds = creds
					if !opts.RequireMutable {
						t.Errorf("expected RequireMutable=true")
					}
					return nil
				},
				nil,
				onedrive.AuthOptions{},
			)

			if action == "disconnect" {
				if err := svc.Disconnect(); err != nil {
					t.Fatal(err)
				}
				st := svc.Status()
				if !st.Configured || st.Connected || st.AccountID != nil {
					t.Fatalf("unexpected status after disconnect: %+v", st)
				}
				if !persistCalled || committedCfg["client_id"] != "client-id" || len(committedCreds) != 0 {
					t.Fatalf("unexpected persisted state: called=%t cfg=%v creds=%v", persistCalled, committedCfg, committedCreds)
				}
			} else {
				if _, err := svc.StartAuthorization(""); err != nil {
					t.Fatal(err)
				}
				st := svc.Status()
				if !st.Connected || st.AccountID == nil || *st.AccountID != "account-a" {
					t.Fatalf("start_authorization cleared existing session: %+v", st)
				}
				if persistCalled {
					t.Fatal("start_authorization should not persist state")
				}
			}
		})
	}
}

func TestOnlyValidAccountIdentityIsPersistedAndRestored(t *testing.T) {
	type profileCase struct {
		name      string
		accountID any
		result    any // int HTTP status or "timeout" / "malformed"
		wantCode  fault.Code
	}
	cases := []profileCase{
		{"valid", "graph-user-id", 200, ""},
		{"nil-id", nil, 200, fault.Provider},
		{"empty-id", "", 200, fault.Provider},
		{"int-id", 123, 200, fault.Provider},
		{"401", "graph-user-id", 401, fault.Authentication},
		{"403", "graph-user-id", 403, fault.Authentication},
		{"429", "graph-user-id", 429, fault.RateLimit},
		{"503", "graph-user-id", 503, fault.Provider},
		{"timeout", "graph-user-id", "timeout", fault.Provider},
		{"malformed", "graph-user-id", "malformed", fault.Provider},
	}

	for _, existing := range []bool{false, true} {
		for _, tc := range cases {
			name := tc.name
			if existing {
				name = "existing-" + name
			}
			t.Run(name, func(t *testing.T) {
				initial := map[string]string{"client_id": "client-id"}
				if existing {
					initial["refresh_token"] = "old-refresh"
					initial["account_id"] = "old-account"
				}
				committed := maps.Clone(initial)

				var calls []string
				var capturedVerifier string
				httpClient := &http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						calls = append(calls, r.Method)
						if r.Method == http.MethodPost {
							raw, _ := io.ReadAll(r.Body)
							form, _ := url.ParseQuery(string(raw))
							capturedVerifier = form.Get("code_verifier")
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"application/json"}},
								Body:       io.NopCloser(strings.NewReader(`{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":3600}`)),
							}, nil
						}
						switch res := tc.result.(type) {
						case string:
							if res == "timeout" {
								return nil, errors.New("fixture-secret timeout")
							}
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{},
								Body:       io.NopCloser(strings.NewReader("fixture-secret")),
							}, nil
						case int:
							if res != http.StatusOK {
								return &http.Response{
									StatusCode: res,
									Header:     http.Header{},
									Body:       io.NopCloser(strings.NewReader("fixture-secret")),
								}, nil
							}
							body, _ := json.Marshal(map[string]any{
								"id":          tc.accountID,
								"displayName": "Test User",
								"mail":        "test@example.com",
							})
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": []string{"application/json"}},
								Body:       io.NopCloser(strings.NewReader(string(body))),
							}, nil
						default:
							t.Fatalf("unexpected profile result type: %T", tc.result)
							return nil, nil
						}
					}),
				}

				persist := func(cfg map[string]any, creds map[string]string, _ storage.AuthPersistOptions) error {
					next := maps.Clone(creds)
					if cid, ok := cfg["client_id"].(string); ok && cid != "" {
						next["client_id"] = cid
					}
					committed = next
					return nil
				}

				svc := onedrive.NewAuthService("http://localhost:8000/auth/storage/callback", maps.Clone(initial), persist, nil, onedrive.AuthOptions{
					HTTPClient: httpClient,
				})
				start, err := svc.StartAuthorization("")
				if err != nil {
					t.Fatal(err)
				}
				parsedURL, _ := url.Parse(start.AuthorizationURL)
				challenge := parsedURL.Query().Get("code_challenge")

				err = svc.FinishAuthorization(context.Background(), "fixture-code", start.State)
				if tc.wantCode != "" {
					var fe *fault.Error
					if !errors.As(err, &fe) || fe.Code != tc.wantCode {
						t.Fatalf("expected %s, got %v", tc.wantCode, err)
					}
					if strings.Contains(fe.Message, "fixture-secret") {
						t.Fatalf("upstream secret leaked: %s", fe.Message)
					}
					st := svc.Status()
					wantID := ""
					if existing {
						wantID = "old-account"
					}
					gotID := ""
					if st.AccountID != nil {
						gotID = *st.AccountID
					}
					if st.Connected != existing || gotID != wantID {
						t.Fatalf("failed finish mutated session: %+v", st)
					}
					if !reflect.DeepEqual(committed, initial) {
						t.Fatalf("committed state changed on failure: got %v want %v", committed, initial)
					}
					if !reflect.DeepEqual(calls, []string{"POST", "GET"}) {
						t.Fatalf("unexpected HTTP call sequence: %v", calls)
					}
					return
				}

				if err != nil {
					t.Fatalf("expected success, got %v", err)
				}
				// Verify PKCE S256 matches the code_verifier sent to token endpoint.
				sum := sha256.Sum256([]byte(capturedVerifier))
				if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
					t.Fatalf("PKCE challenge did not match verifier sent to token endpoint")
				}
				if !reflect.DeepEqual(calls, []string{"POST", "GET"}) {
					t.Fatalf("unexpected HTTP call sequence: %v", calls)
				}
				if _, leaked := committed["access_token"]; leaked {
					t.Fatal("access_token must never be persisted")
				}
				if committed["account_id"] != "graph-user-id" {
					t.Fatalf("unexpected committed account_id: %v", committed)
				}

				restarted := onedrive.NewAuthService("http://localhost:8000/auth/storage/callback", maps.Clone(committed), nil, nil, onedrive.AuthOptions{})
				st := restarted.Status()
				if !st.Connected || st.AccountID == nil || *st.AccountID != "graph-user-id" ||
					st.AccountEmail == nil || *st.AccountEmail != "test@example.com" ||
					st.AccountDisplayName == nil || *st.AccountDisplayName != "Test User" {
					t.Fatalf("restarted auth status mismatch: %+v", st)
				}
			})
		}
	}
}

func TestConcurrentAccessTokenRefreshCoalescesIntoOneRequest(t *testing.T) {
	clk := newStepClock(time.Date(2026, 10, 29, 0, 0, 0, 0, time.UTC))
	var tokenCalls atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{}, 1)

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := tokenCalls.Add(1)
			select {
			case started <- struct{}{}:
			default:
			}
			<-gate
			body := `{"access_token":"fresh-access-1","refresh_token":"rotated-refresh-1","expires_in":3600}`
			if n > 1 {
				body = `{"access_token":"fresh-access-2","refresh_token":"rotated-refresh-2","expires_in":3600}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	var persistMu sync.Mutex
	var lastCreds map[string]string
	var lastRequireMutable bool
	svc := onedrive.NewAuthService(
		"http://localhost:8000/auth/storage/callback",
		map[string]string{
			"client_id":     "client-id",
			"refresh_token": "initial-refresh",
			"account_id":    "acc-1",
		},
		func(_ map[string]any, creds map[string]string, opts storage.AuthPersistOptions) error {
			persistMu.Lock()
			lastCreds = maps.Clone(creds)
			lastRequireMutable = opts.RequireMutable
			persistMu.Unlock()
			return nil
		},
		nil,
		onedrive.AuthOptions{HTTPClient: httpClient, Clock: clk},
	)

	const goroutines = 8
	results := make([]string, goroutines)
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := range goroutines {
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = svc.AccessToken(context.Background(), false)
		}(i)
	}
	<-started
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()

	if tokenCalls.Load() != 1 {
		t.Fatalf("expected 1 coalesced token refresh, got %d", tokenCalls.Load())
	}
	for i := range goroutines {
		if errs[i] != nil || results[i] != "fresh-access-1" {
			t.Fatalf("goroutine %d: got token=%q err=%v", i, results[i], errs[i])
		}
	}
	if lastCreds["refresh_token"] != "rotated-refresh-1" || lastRequireMutable {
		t.Fatalf("unexpected persisted refresh state: creds=%v requireMutable=%t", lastCreds, lastRequireMutable)
	}
}

func TestLateRefreshCannotOverwriteReplacementAccount(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	refreshStarted := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var committed map[string]string
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return jsonResponse(http.StatusOK, map[string]any{
				"id": "replacement", "displayName": 123, "mail": false, "userPrincipalName": "replacement@example.com",
			}, nil), nil
		}
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		if r.Form.Get("grant_type") == "refresh_token" {
			close(refreshStarted)
			select {
			case <-releaseRefresh:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			return jsonResponse(http.StatusOK, map[string]any{
				"access_token": "late-access", "refresh_token": "late-refresh", "expires_in": 3600,
			}, nil), nil
		}
		return jsonResponse(http.StatusOK, map[string]any{
			"access_token": "replacement-access", "refresh_token": "replacement-refresh", "expires_in": 3600,
		}, nil), nil
	})}
	svc := onedrive.NewAuthService("http://localhost/auth/storage/callback", map[string]string{
		"client_id": "app", "refresh_token": "old-refresh", "account_id": "old-account",
	}, func(_ map[string]any, creds map[string]string, _ storage.AuthPersistOptions) error {
		committed = maps.Clone(creds)
		return nil
	}, nil, onedrive.AuthOptions{HTTPClient: httpClient})
	start, err := svc.StartAuthorization("")
	if err != nil {
		t.Fatal(err)
	}
	refreshDone := make(chan error, 1)
	go func() {
		_, err := svc.AccessToken(ctx, false)
		refreshDone <- err
	}()
	select {
	case <-refreshStarted:
	case <-ctx.Done():
		t.Fatal("old-account refresh did not start")
	}
	if err := svc.FinishAuthorization(ctx, "replacement-code", start.State); err != nil {
		t.Fatal(err)
	}
	close(releaseRefresh)
	var fe *fault.Error
	select {
	case err := <-refreshDone:
		if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
			t.Fatalf("expected stale refresh to be rejected, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal("old-account refresh did not finish")
	}
	if committed["account_id"] != "replacement" || committed["refresh_token"] != "replacement-refresh" {
		t.Fatal("saved credentials do not belong to the replacement account")
	}
	status := svc.Status()
	if !status.Connected || status.AccountID == nil || *status.AccountID != "replacement" ||
		status.AccountDisplayName != nil || status.AccountEmail == nil || *status.AccountEmail != "replacement@example.com" {
		t.Fatalf("unexpected replacement account profile: %+v", status)
	}
}

func TestRefreshRevocationExpiresSessionWhileTransientFailurePreservesIt(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         int
		wantCode       fault.Code
		wantStillValid bool
	}{
		{"revoked-400", 400, fault.Authentication, false},
		{"revoked-401", 401, fault.Authentication, false},
		{"rate-limited-429", 429, fault.RateLimit, true},
		{"outage-503", 503, fault.Provider, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			persistedCreds := map[string]string{
				"refresh_token": "fixture-refresh",
				"account_id":    "acc-1",
			}
			httpClient := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: tc.status,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`)),
					}, nil
				}),
			}
			svc := onedrive.NewAuthService(
				"http://localhost:8000/auth/storage/callback",
				map[string]string{
					"client_id":     "client-id",
					"refresh_token": "fixture-refresh",
					"account_id":    "acc-1",
				},
				func(_ map[string]any, creds map[string]string, opts storage.AuthPersistOptions) error {
					if opts.RequireMutable {
						t.Errorf("revocation/refresh persist must allow RequireMutable=false")
					}
					persistedCreds = maps.Clone(creds)
					return nil
				},
				nil,
				onedrive.AuthOptions{HTTPClient: httpClient},
			)
			_, err := svc.AccessToken(context.Background(), false)
			var fe *fault.Error
			if !errors.As(err, &fe) || fe.Code != tc.wantCode {
				t.Fatalf("expected %s, got %v", tc.wantCode, err)
			}
			if svc.Status().Connected != tc.wantStillValid {
				t.Fatalf("connected=%t, want %t", svc.Status().Connected, tc.wantStillValid)
			}
			if (persistedCreds["refresh_token"] != "") != tc.wantStillValid {
				t.Fatalf("persisted credentials mismatch: %v", persistedCreds)
			}
		})
	}
}

type failingRepo struct {
	base   storage.Repository
	mu     sync.Mutex
	failOn bool
}

func (r *failingRepo) Load() (*storage.State, error) { return r.base.Load() }
func (r *failingRepo) Save(state storage.State) error {
	r.mu.Lock()
	fail := r.failOn
	r.mu.Unlock()
	if fail {
		return &fault.Error{Code: fault.Provider, Message: "Disk unavailable"}
	}
	return r.base.Save(state)
}

func TestStorageManagerOAuthGuardsStaleConfigFailedSaveAndBusyCallback(t *testing.T) {
	newManager := func(t *testing.T, rt roundTripFunc) (*storage.Manager, *failingRepo, string) {
		t.Helper()
		tmp := t.TempDir()
		reg, err := storage.NewRegistry([]storage.ProviderDefinition{
			{
				Info: storage.ProviderInfo{
					ProviderType: "local",
					Locations:    []string{"root", "path", "id"},
					CanRename:    true,
					LocalPicker:  true,
				},
			},
			onedrive.Definition(storage.ProviderInfo{
				ProviderType: "onedrive",
				Locations:    []string{"root", "id"},
				CanRename:    true,
				BrowserAuth:  true,
			}, onedrive.DefinitionOptions{
				RedirectURI: "http://localhost/auth/storage/callback",
				HTTPClient:  &http.Client{Transport: rt},
			}),
		})
		if err != nil {
			t.Fatal(err)
		}
		repo := &failingRepo{base: statefile.New(filepath.Join(tmp, "settings.json"), nil)}
		mgr, err := storage.Bootstrap(reg, repo, filepath.Join(tmp, "files"), storage.ManagerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		info, err := mgr.Create(storage.CreateRequest{
			ProviderType: "onedrive",
			Name:         "Account",
			Config:       map[string]any{"client_id": "app"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return mgr, repo, info.StorageID
	}

	t.Run("old oauth response cannot overwrite new configuration", func(t *testing.T) {
		waiting := make(chan struct{})
		release := make(chan struct{})
		mgr, _, storageID := newManager(t, func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				close(waiting)
				<-release
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"fixture-access","refresh_token":"obsolete-token"}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"acc-1"}`)),
			}, nil
		})
		defer func() { _ = mgr.Close(context.Background()) }()

		start, err := mgr.StartAuthorization(storageID, "http://localhost/auth/storage/callback")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := mgr.FinishAuthorization(context.Background(), "fixture-code", start.State, "")
			done <- err
		}()
		<-waiting
		if _, err := mgr.Update(storageID, storage.UpdateRequest{Config: map[string]any{"client_id": "replacement"}}); err != nil {
			t.Fatal(err)
		}
		close(release)
		err = <-done
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.StorageChanged {
			t.Fatalf("expected STORAGE_CONNECTION_CHANGED, got %v", err)
		}
		rec, _ := mgr.Record(storageID)
		if rec.Config["client_id"] != "replacement" || len(rec.Credentials) != 0 {
			t.Fatalf("obsolete callback corrupted record: %+v", rec)
		}
	})

	t.Run("failed disconnect save keeps previous session", func(t *testing.T) {
		mgr, repo, storageID := newManager(t, nil)
		defer func() { _ = mgr.Close(context.Background()) }()

		if err := mgr.PersistAuth(storageID, map[string]any{"client_id": "app"}, map[string]string{
			"account_id":    "account-a",
			"refresh_token": "committed-token",
		}, storage.AuthPersistOptions{RequireMutable: true}); err != nil {
			t.Fatal(err)
		}
		authSvc, err := mgr.Auth(storageID, true)
		if err != nil {
			t.Fatal(err)
		}
		repo.mu.Lock()
		repo.failOn = true
		repo.mu.Unlock()

		err = authSvc.Disconnect()
		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.Provider {
			t.Fatalf("expected PROVIDER_ERROR, got %v", err)
		}
		if !authSvc.Status().Connected {
			t.Fatal("failed disconnect save should keep previous connected session")
		}
		rec, _ := mgr.Record(storageID)
		if rec.Credentials["refresh_token"] != "committed-token" {
			t.Fatalf("record credentials altered on failed save: %+v", rec.Credentials)
		}
	})

	t.Run("callback rejected while busy discards uncommitted tokens", func(t *testing.T) {
		waiting := make(chan struct{})
		release := make(chan struct{})
		mgr, _, storageID := newManager(t, func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"fixture-access","refresh_token":"uncommitted-token"}`)),
				}, nil
			}
			close(waiting)
			<-release
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"acc-1"}`)),
			}, nil
		})
		defer func() { _ = mgr.Close(context.Background()) }()

		start, err := mgr.StartAuthorization(storageID, "http://localhost/auth/storage/callback")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := mgr.FinishAuthorization(context.Background(), "fixture-code", start.State, "")
			done <- err
		}()
		<-waiting
		rev, _ := mgr.Revision(storageID)
		guard, err := mgr.AcquireExecution(storageID, rev)
		if err != nil {
			t.Fatal(err)
		}
		close(release)
		err = <-done
		guard.Release()

		var fe *fault.Error
		if !errors.As(err, &fe) || fe.Code != fault.StorageBusy {
			t.Fatalf("expected STORAGE_BUSY, got %v", err)
		}
		authSvc, _ := mgr.Auth(storageID, true)
		if authSvc.Status().Connected {
			t.Fatal("busy callback must not leave tokens connected")
		}
		rec, _ := mgr.Record(storageID)
		if len(rec.Credentials) != 0 {
			t.Fatalf("busy callback persisted credentials: %v", rec.Credentials)
		}
	})
}
