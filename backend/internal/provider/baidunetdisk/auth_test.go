package baidunetdisk

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/runoobjerry/Rename_Studio/backend/internal/fault"
)

func TestAuthBuildAuthorizationURLAndMissingCredentials(t *testing.T) {
	missingSecret := NewAuthService(
		"http://localhost:8000/auth/storage/callback",
		map[string]string{"client_id": "app-key"},
		AuthOptions{},
	)
	if st := missingSecret.Status(); st.Configured || st.Connected {
		t.Fatalf("expected unconfigured status when client_secret missing, got %+v", st)
	}
	_, err := missingSecret.BuildAuthorizationURL("", "state-1", "verifier")
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Validation {
		t.Fatalf("expected VALIDATION_ERROR without client_secret, got %v", err)
	}

	svc := NewAuthService(
		"http://localhost:8000/auth/storage/callback",
		map[string]string{
			"client_id":     "app-key",
			"client_secret": "secret-key",
		},
		AuthOptions{},
	)
	rawURL, err := svc.BuildAuthorizationURL("", "state-xyz", "verifier-unused")
	if err != nil {
		t.Fatalf("BuildAuthorizationURL failed: %v", err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("invalid auth URL %q: %v", rawURL, err)
	}
	if parsed.Scheme+"://"+parsed.Host+parsed.Path != AuthorizeURL {
		t.Fatalf("unexpected authorize base URL: %s", rawURL)
	}
	q := parsed.Query()
	if q.Get("response_type") != "code" ||
		q.Get("client_id") != "app-key" ||
		q.Get("redirect_uri") != "http://localhost:8000/auth/storage/callback" ||
		q.Get("scope") != "basic,netdisk" ||
		q.Get("authorization_type") != "directory" ||
		q.Get("state") != "state-xyz" {
		t.Fatalf("unexpected query params: %v", q)
	}
	if q.Get("code_challenge") != "" || q.Get("code_challenge_method") != "" {
		t.Fatalf("expected PKCE parameters omitted, got %v", q)
	}
}

func TestAuthExchangeAndLoadProfile(t *testing.T) {
	cases := []struct {
		name      string
		tokenBody string
		uinfoBody string
		wantName  string
	}{
		{
			name:      "flat token response and baidu_name with empty netdisk_name",
			tokenBody: `{"access_token":"acc-1","refresh_token":"ref-1","expires_in":2592000,"scope":"basic,netdisk","authorized_paths":[]}`,
			uinfoBody: `{"errno":0,"uk":123456789,"baidu_name":"百度用户A","netdisk_name":""}`,
			wantName:  "百度用户A",
		},
		{
			name:      "data-wrapped token response and netdisk_name fallback",
			tokenBody: `{"errno":0,"data":{"access_token":"acc-2","refresh_token":"ref-2","expires_in":3600,"scope":"basic,netdisk","authorized_paths":["/文档"]}}`,
			uinfoBody: `{"errno":0,"uk":987654321,"baidu_name":"","netdisk_name":"网盘昵称B"}`,
			wantName:  "网盘昵称B",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sawTokenMethod, sawGrantType, sawUserAgent bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("User-Agent") == UserAgent {
					sawUserAgent = true
				}
				switch r.URL.Path {
				case "/xpan/oauth/get":
					q := r.URL.Query()
					sawTokenMethod = q.Get("method") == "token"
					sawGrantType = q.Get("grant_type") == "authorization_code" &&
						q.Get("code") == "one-time-code" &&
						q.Get("client_id") == "app-key" &&
						q.Get("client_secret") == "secret-key" &&
						q.Get("redirect_uri") == "http://localhost:8000/auth/storage/callback"
					_, _ = w.Write([]byte(tc.tokenBody))
				case "/rest/2.0/xpan/nas":
					q := r.URL.Query()
					if q.Get("method") != "uinfo" || q.Get("access_token") == "" {
						t.Errorf("unexpected uinfo query: %v", q)
					}
					if r.Header.Get("Authorization") != "" {
						t.Errorf("expected no Bearer header for uinfo, got %q", r.Header.Get("Authorization"))
					}
					_, _ = w.Write([]byte(tc.uinfoBody))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			svc := NewAuthService(
				"http://localhost:8000/auth/storage/callback",
				map[string]string{
					"client_id":     "app-key",
					"client_secret": "secret-key",
				},
				AuthOptions{
					TokenURL:    srv.URL + "/xpan/oauth/get?method=token",
					UserInfoURL: srv.URL + "/rest/2.0/xpan/nas",
					HTTPClient:  srv.Client(),
				},
			)

			tokens, profile, err := svc.ExchangeAndLoadProfile(
				t.Context(),
				"one-time-code",
				"unused-verifier",
				"http://localhost:8000/auth/storage/callback",
			)
			if err != nil {
				t.Fatalf("ExchangeAndLoadProfile failed: %v", err)
			}
			if !sawTokenMethod || !sawGrantType || !sawUserAgent {
				t.Fatalf("missing expected request fields: method=%v grant=%v ua=%v", sawTokenMethod, sawGrantType, sawUserAgent)
			}
			if tokens.Scope != RequiredScope || tokens.AccessToken == "" || tokens.RefreshToken == "" {
				t.Fatalf("unexpected tokens: %+v", tokens)
			}
			if profile.DisplayName == nil || *profile.DisplayName != tc.wantName || profile.ID == "" || profile.Email != nil {
				t.Fatalf("unexpected profile: %+v", profile)
			}
		})
	}
}

func TestAuthExchangeRejectionsAndRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token-missing-scope":
			_, _ = w.Write([]byte(`{"access_token":"a","refresh_token":"r","expires_in":3600,"scope":"basic"}`))
		case "/token-invalid-grant":
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"secret-must-not-leak"}`))
		case "/refresh-rotate":
			q := r.URL.Query()
			if q.Get("grant_type") != "refresh_token" || q.Get("refresh_token") != "old-refresh" ||
				q.Get("client_id") != "app-key" || q.Get("client_secret") != "secret-key" {
				t.Errorf("unexpected refresh query: %v", q)
			}
			_, _ = w.Write([]byte(`{"access_token":"new-access","refresh_token":"new-refresh","expires_in":7200,"scope":"basic,netdisk"}`))
		case "/refresh-keep-old":
			_, _ = w.Write([]byte(`{"access_token":"new-access-2","expires_in":7200}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	baseState := map[string]string{"client_id": "app-key", "client_secret": "secret-key"}

	missingScope := NewAuthService("http://localhost:8000/auth/storage/callback", baseState, AuthOptions{
		TokenURL:   srv.URL + "/token-missing-scope",
		HTTPClient: srv.Client(),
	})
	_, _, err := missingScope.ExchangeAndLoadProfile(t.Context(), "code", "", "")
	if fe, ok := errors.AsType[*fault.Error](err); !ok || fe.Code != fault.Authentication {
		t.Fatalf("expected AUTHENTICATION_ERROR on missing netdisk scope, got %v", err)
	}

	invalidGrant := NewAuthService("http://localhost:8000/auth/storage/callback", baseState, AuthOptions{
		TokenURL:   srv.URL + "/token-invalid-grant",
		HTTPClient: srv.Client(),
	})
	_, _, err = invalidGrant.ExchangeAndLoadProfile(t.Context(), "code", "", "")
	fe, ok := errors.AsType[*fault.Error](err)
	if !ok || fe.Code != fault.Authentication || strings.Contains(fe.Message, "secret-must-not-leak") {
		t.Fatalf("expected sanitized AUTHENTICATION_ERROR, got %v", err)
	}

	rotating := NewAuthService("http://localhost:8000/auth/storage/callback", baseState, AuthOptions{
		RefreshURL: srv.URL + "/refresh-rotate",
		HTTPClient: srv.Client(),
	})
	refreshed, err := rotating.RefreshTokens(t.Context(), "old-refresh", "netdisk")
	if err != nil || refreshed.AccessToken != "new-access" || refreshed.RefreshToken != "new-refresh" ||
		time.Until(refreshed.ExpiresAt) <= time.Hour {
		t.Fatalf("unexpected rotated refresh result: %+v err=%v", refreshed, err)
	}

	fallback := NewAuthService("http://localhost:8000/auth/storage/callback", baseState, AuthOptions{
		RefreshURL: srv.URL + "/refresh-keep-old",
		HTTPClient: srv.Client(),
	})
	kept, err := fallback.RefreshTokens(t.Context(), "old-refresh", "netdisk")
	if err != nil || kept.AccessToken != "new-access-2" || kept.RefreshToken != "old-refresh" || kept.Scope != RequiredScope {
		t.Fatalf("unexpected fallback refresh result: %+v err=%v", kept, err)
	}
}
