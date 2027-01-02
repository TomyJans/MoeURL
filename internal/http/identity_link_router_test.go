package http_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	apphttp "github.com/TomyJan/MoeURL/internal/http"
	"github.com/TomyJan/MoeURL/internal/oidc"
	"github.com/stretchr/testify/require"
)

type identityLinkRouterPort struct{}

func (identityLinkRouterPort) List(context.Context, string, string) (oidc.IdentityLinkList, error) {
	return oidc.IdentityLinkList{CanLink: true, Providers: []oidc.IdentityLinkProvider{}}, nil
}
func (identityLinkRouterPort) Start(context.Context, string, string, string, string) (oidc.IdentityLinkStart, error) {
	return oidc.IdentityLinkStart{AuthorizationURL: "https://id.example/authorize", ExpiresAt: time.Now().Add(time.Minute), BrowserBinding: "browser", BindingCookieName: "moeurl_oidc_link_test"}, nil
}
func (identityLinkRouterPort) Callback(_ context.Context, session, key, code, state, browser string) error {
	if session != "session" || key != "company" || code != "code" || state != "state" || browser == "" {
		return oidc.ErrLoginFailed
	}
	return nil
}
func TestIdentityLinkRouterRequiresExpectedHeaderOnlyForAPI(t *testing.T) {
	router := apphttp.NewRouter(apphttp.Dependencies{OIDCIdentityLink: identityLinkRouterPort{}, PublicBaseURL: "http://links.example.test"})
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/v1/account/oidc/identities", ""},
		{"POST", "/api/v1/account/oidc/company/link/start", `{"currentPassword":"password"}`},
	} {
		r := httptest.NewRequest(tc.method, "http://links.example.test"+tc.path, strings.NewReader(tc.body))
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
		r.Header.Set("Content-Type", "application/json")
		if tc.method == http.MethodPost {
			r.Header.Set("Origin", "http://links.example.test")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), `"code":100001`)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	// Top-level IdP navigation carries cookies, with no expected-user header.
	r := httptest.NewRequest("GET", "/api/v1/account/oidc/company/link/callback?state=state&code=code", nil)
	r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
	// The cookie name is state-derived and is independent from login correlation.
	r.AddCookie(&http.Cookie{Name: "moeurl_oidc_link_S6aXNcpTdl7Wpwnt", Value: "browser"})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	require.Equal(t, 303, w.Code)
	require.Equal(t, "/profile?oidcLinkResult=linked", w.Header().Get("Location"))
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
}

// A real persisted attempt must pass the router callback with only its exact session and correlation cookies.
func TestIdentityLinkRouterRealAttemptCallbackWithoutHeader(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	actor := uuid.NewString()
	provider := uuid.NewString()
	box, err := oidc.NewSecretBox(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32)))
	require.NoError(t, err)
	secret, err := box.Seal("provider-secret", provider, []byte("client-secret"))
	require.NoError(t, err)
	hash, err := auth.HashPassword(" local password ")
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `with seeded_group as (insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values(gen_random_uuid(),'user','User','[]',true,now(),now()) returning id) insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) select $1::text::uuid,'local-router','Original',$2,id,'active',false,now(),now() from seeded_group`, actor, hash)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `insert into oidc_provider(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at) values($1,'company','Company','https://id.example.com','client',$2,'https://id.example.com/auth','https://id.example.com/token','https://id.example.com/jwks','["example.com"]',true,now(),now())`, provider, secret)
	require.NoError(t, err)
	session, err := auth.NewSessionService(pool, time.Hour).Create(t.Context(), actor)
	require.NoError(t, err)
	protocol := &identityLinkRouterProtocol{}
	service := oidc.NewIdentityLinkService(pool, auth.NewService(pool, time.Hour), protocol, box, "https://links.example.com", false)
	router := apphttp.NewRouter(apphttp.Dependencies{OIDCIdentityLink: service, CurrentUser: auth.NewService(pool, time.Hour), PublicBaseURL: "https://links.example.com"})
	r := httptest.NewRequest("POST", "https://links.example.com/api/v1/account/oidc/company/link/start", strings.NewReader(`{"currentPassword":" local password "}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://links.example.com")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-MoeURL-Expected-User-ID", actor)
	r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session.ID})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	var result struct {
		Code int
		Data map[string]any
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Zero(t, result.Code, w.Body.String())
	require.Len(t, result.Data, 2)
	require.Len(t, w.Result().Cookies(), 1)
	callback := httptest.NewRequest("GET", "/api/v1/account/oidc/company/link/callback?state="+protocol.state+"&code=code", nil)
	callback.AddCookie(w.Result().Cookies()[0])
	callback.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session.ID})
	out := httptest.NewRecorder()
	router.ServeHTTP(out, callback)
	require.Equal(t, 303, out.Code)
	require.Equal(t, "/profile?oidcLinkResult=linked", out.Header().Get("Location"))
	require.Len(t, out.Result().Cookies(), 1)
	require.NotEqual(t, auth.SessionCookieName, out.Result().Cookies()[0].Name)
	var owner string
	require.NoError(t, pool.QueryRow(t.Context(), `select user_id::text from external_identity where provider_id=$1 and subject='router-subject'`, provider).Scan(&owner))
	require.Equal(t, actor, owner)
	var users, sessions int
	require.NoError(t, pool.QueryRow(t.Context(), `select (select count(*) from app_user),(select count(*) from session)`).Scan(&users, &sessions))
	require.Equal(t, 1, users)
	require.Equal(t, 1, sessions)
}

type identityLinkRouterProtocol struct{ state, nonce string }

func (p *identityLinkRouterProtocol) AuthorizationURL(_ oidc.RuntimeProvider, redirect, state, nonce, challenge string) string {
	p.state, p.nonce = state, nonce
	return "https://id.example.com/auth"
}
func (p *identityLinkRouterProtocol) ExchangeAndVerify(context.Context, oidc.RuntimeProvider, string, string, string) (oidc.IdentityClaims, error) {
	return oidc.IdentityClaims{Subject: "router-subject", Email: "person@example.com", EmailVerified: true, Nonce: p.nonce}, nil
}
