package onedrive_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/provider/onedrive"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAuthorizationURLUsesConsumersTenantStateAndPKCE(t *testing.T) {
	unconfigured := onedrive.NewAuthService(
		"http://localhost:8000/auth/storage/callback",
		map[string]string{},
		onedrive.AuthOptions{},
	)
	if _, err := unconfigured.BuildAuthorizationURL("", "state-1", "verifier-1"); err == nil {
		t.Fatal("expected missing client_id to fail")
	}

	svc := onedrive.NewAuthService(
		"http://localhost:8000/auth/storage/callback",
		map[string]string{"client_id": "client-id"},
		onedrive.AuthOptions{},
	)
	const verifier = "fixture-pkce-verifier-012345678901234567890123"
	authURL, err := svc.BuildAuthorizationURL("", "fixture-state", verifier)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "login.microsoftonline.com" || parsed.Path != "/consumers/oauth2/v2.0/authorize" {
		t.Fatalf("unexpected authorize endpoint: %s", authURL)
	}
	sum := sha256.Sum256([]byte(verifier))
	wantChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

	q := parsed.Query()
	if q.Get("client_id") != "client-id" ||
		q.Get("response_type") != "code" ||
		q.Get("response_mode") != "query" ||
		q.Get("scope") != onedrive.Scopes ||
		q.Get("redirect_uri") != "http://localhost:8000/auth/storage/callback" ||
		q.Get("prompt") != "select_account" ||
		q.Get("code_challenge_method") != "S256" ||
		q.Get("state") != "fixture-state" ||
		q.Get("code_challenge") != wantChallenge {
		t.Fatalf("unexpected authorize query params: %v", q)
	}
}

func TestExchangeAndLoadProfileValidatesGraphIdentityAndFallbacks(t *testing.T) {
	type profileCase struct {
		name     string
		body     any
		result   any // int HTTP status or "timeout" / "malformed"
		wantCode fault.Code
	}
	cases := []profileCase{
		{"valid-mail", map[string]any{"id": "graph-user-id", "displayName": "Test User", "mail": "test@example.com"}, 200, ""},
		{"fallback-upn-and-nonstring-optionals", map[string]any{"id": "graph-user-id", "displayName": 123, "mail": false, "userPrincipalName": "upn@example.com"}, 200, ""},
		{"nil-id", map[string]any{"id": nil, "displayName": "Test User"}, 200, fault.Provider},
		{"empty-id", map[string]any{"id": "", "displayName": "Test User"}, 200, fault.Provider},
		{"int-id", map[string]any{"id": 123, "displayName": "Test User"}, 200, fault.Provider},
		{"401", nil, 401, fault.Authentication},
		{"403", nil, 403, fault.Authentication},
		{"429", nil, 429, fault.RateLimit},
		{"503", nil, 503, fault.Provider},
		{"timeout", nil, "timeout", fault.Provider},
		{"malformed", nil, "malformed", fault.Provider},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
						raw, _ := json.Marshal(tc.body)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(string(raw))),
						}, nil
					default:
						t.Fatalf("unexpected profile result type: %T", tc.result)
						return nil, nil
					}
				}),
			}

			svc := onedrive.NewAuthService(
				"http://localhost:8000/auth/storage/callback",
				map[string]string{"client_id": "client-id"},
				onedrive.AuthOptions{HTTPClient: httpClient},
			)
			tokens, profile, err := svc.ExchangeAndLoadProfile(t.Context(), "fixture-code", "fixture-verifier", "")
			if !slices.Equal(calls, []string{"POST", "GET"}) {
				t.Fatalf("unexpected HTTP call sequence: %v", calls)
			}
			// ExchangeAndLoadProfile must never mutate in-memory state on its own.
			if svc.Status().Connected {
				t.Fatal("ExchangeAndLoadProfile mutated in-memory state")
			}

			if tc.wantCode != "" {
				fe, ok := errors.AsType[*fault.Error](err)
				if !ok || fe.Code != tc.wantCode {
					t.Fatalf("expected %s, got %v", tc.wantCode, err)
				}
				if strings.Contains(fe.Message, "fixture-secret") {
					t.Fatalf("upstream secret leaked: %s", fe.Message)
				}
				return
			}

			if err != nil {
				t.Fatalf("expected success, got %v", err)
			}
			if capturedVerifier != "fixture-verifier" || tokens.AccessToken != "fixture-access" || tokens.RefreshToken != "fixture-refresh" {
				t.Fatalf("unexpected tokens/verifier: verifier=%q tokens=%+v", capturedVerifier, tokens)
			}
			if profile.ID != "graph-user-id" {
				t.Fatalf("unexpected profile ID: %+v", profile)
			}
			if tc.name == "fallback-upn-and-nonstring-optionals" {
				if profile.DisplayName != nil || profile.Email == nil || *profile.Email != "upn@example.com" {
					t.Fatalf("unexpected fallback profile: %+v", profile)
				}
			} else if profile.DisplayName == nil || *profile.DisplayName != "Test User" ||
				profile.Email == nil || *profile.Email != "test@example.com" {
				t.Fatalf("unexpected valid profile: %+v", profile)
			}
		})
	}
}
