package oidc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

type identityLinkFixture struct {
	pool              *pgxpool.Pool
	service           *IdentityLinkService
	protocol          *protocolStub
	userID, sessionID string
}

func newIdentityLinkFixture(t *testing.T) *identityLinkFixture {
	t.Helper()
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	box := testSecretBox(t)
	provider := identityTestProvider(t, pool)
	secret, err := box.Seal(providerSecretPurpose, uuidString(provider.ID), []byte("client-secret"))
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update oidc_provider set client_secret_ciphertext=$2 where id=$1`, provider.ID, secret)
	require.NoError(t, err)
	hash, err := auth.HashPassword(" raw password ")
	require.NoError(t, err)
	userID := uuid.NewString()
	_, err = pool.Exec(t.Context(), `insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) select $1,$2,'Original nickname',$3,id,'active',false,now(),now() from user_group where key='user'`, userID, "local-"+userID, hash)
	require.NoError(t, err)
	session, err := auth.NewSessionService(pool, time.Hour).Create(t.Context(), userID)
	require.NoError(t, err)
	protocol := &protocolStub{authorizationLocation: "https://id.example.com/authorize", claims: IdentityClaims{Subject: "new-subject", Email: "person@example.com", EmailVerified: true}}
	service := NewIdentityLinkService(pool, auth.NewService(pool, time.Hour), protocol, box, "https://links.example.com", false)
	return &identityLinkFixture{pool, service, protocol, userID, session.ID}
}
func (f *identityLinkFixture) start(t *testing.T) IdentityLinkStart {
	t.Helper()
	v, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
	require.NoError(t, err)
	f.protocol.claims.Nonce = f.protocol.nonce
	return v
}
func (f *identityLinkFixture) callback(t *testing.T, start IdentityLinkStart) error {
	t.Helper()
	return f.service.Callback(t.Context(), f.sessionID, "company", "code", f.protocol.state, start.BrowserBinding)
}
func (f *identityLinkFixture) count(t *testing.T, table string) int {
	t.Helper()
	var n int
	require.NoError(t, f.pool.QueryRow(t.Context(), "select count(*) from "+table).Scan(&n))
	return n
}

// A bind must add only one identity and one fixed audit row, preserving all account and session fields.
func TestIdentityLinkStartCallbackAndNoOp(t *testing.T) {
	f := newIdentityLinkFixture(t)
	before := linkSnapshot(t, f.pool)
	start := f.start(t)
	var stored sqlc.OidcIdentityLinkAttempt
	var lifetime pgtype.Interval
	digest := sha256.Sum256([]byte(f.protocol.state))
	require.NoError(t, f.pool.QueryRow(t.Context(), `select browser_binding_hash,session_hash,expires_at-created_at,expires_at from oidc_identity_link_attempt where state_hash=$1`, digest[:]).Scan(&stored.BrowserBindingHash, &stored.SessionHash, &lifetime, &stored.ExpiresAt))
	require.Equal(t, int64(300000000), lifetime.Microseconds)
	require.Zero(t, lifetime.Months)
	require.Zero(t, lifetime.Days)
	require.Equal(t, stored.ExpiresAt.Time, start.ExpiresAt)
	browser := sha256.Sum256([]byte(start.BrowserBinding))
	session := sha256.Sum256([]byte(f.sessionID))
	require.Equal(t, browser[:], stored.BrowserBindingHash)
	require.Equal(t, session[:], stored.SessionHash)
	encoded, err := json.Marshal(start)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(encoded))
	require.NoError(t, f.callback(t, start))
	require.Equal(t, before, linkSnapshot(t, f.pool))
	require.Equal(t, 1, f.count(t, "external_identity"))
	require.Equal(t, 1, f.count(t, "audit_log"))
	var actor, resource, action, resourceType string
	var fields []string
	require.NoError(t, f.pool.QueryRow(t.Context(), `select actor_id::text,resource_id,action,resource_type,changed_fields from audit_log`).Scan(&actor, &resource, &action, &resourceType, &fields))
	require.Equal(t, f.userID, actor)
	require.Equal(t, f.userID, resource)
	require.Equal(t, "credential_change", action)
	require.Equal(t, "user", resourceType)
	require.Equal(t, []string{"external_identity"}, fields)
	require.ErrorIs(t, f.callback(t, start), ErrLoginFailed)
	// A second already started attempt resolving to the same owner is a no-op.
	_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
	require.ErrorIs(t, err, ErrIdentityLinkConflict)
}
func linkSnapshot(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var v string
	require.NoError(t, pool.QueryRow(t.Context(), `select jsonb_build_array((select jsonb_agg(to_jsonb(u) order by id) from app_user u),(select jsonb_agg(to_jsonb(s) order by id) from session s),(select jsonb_agg(to_jsonb(m)) from app_user_group_membership m),(select jsonb_agg(to_jsonb(m)) from oidc_identity_group_membership m))::text`).Scan(&v))
	return v
}

func TestIdentityLinkCallbackRechecksAfterExchange(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		want      error
	}{
		{"provider version", `update oidc_provider set updated_at=updated_at+interval '1 microsecond'`, ErrLoginFailed},
		{"provider disabled", `update oidc_provider set enabled=false`, ErrLoginFailed},
		{"session revoked", `update session set revoked_at=clock_timestamp()`, auth.ErrInvalidSession},
		{"session expired", `update session set expires_at=clock_timestamp()-interval '1 second'`, auth.ErrInvalidSession},
		{"password removed", `update app_user set password_hash=null`, auth.ErrPasswordUnavailable},
		{"user disabled", `update app_user set status='disabled'`, auth.ErrInvalidSession},
		{"audit failure", `create function fail_link_audit() returns trigger language plpgsql as $$ begin raise exception 'audit unavailable'; end $$; create trigger fail_link_audit before insert on audit_log for each row execute function fail_link_audit()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			start := f.start(t)
			f.service.protocol = &linkProtocolHook{base: f.protocol, hook: func() { _, err := f.pool.Exec(t.Context(), tc.sql); require.NoError(t, err) }}
			err := f.callback(t, start)
			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			require.Zero(t, f.count(t, "external_identity"))
			require.Zero(t, f.count(t, "audit_log"))
			require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
		})
	}
}

type linkProtocolHook struct {
	base Protocol
	hook func()
}

func (p *linkProtocolHook) AuthorizationURL(r RuntimeProvider, u, s, n, c string) string {
	return p.base.AuthorizationURL(r, u, s, n, c)
}
func (p *linkProtocolHook) ExchangeAndVerify(ctx context.Context, r RuntimeProvider, u, c, v string) (IdentityClaims, error) {
	claims, err := p.base.ExchangeAndVerify(ctx, r, u, c, v)
	p.hook()
	return claims, err
}

func TestIdentityLinkDirectoryAndPrerequisites(t *testing.T) {
	f := newIdentityLinkFixture(t)
	list, err := f.service.List(t.Context(), f.sessionID, f.userID)
	require.NoError(t, err)
	require.True(t, list.CanLink)
	require.Len(t, list.Providers, 1)
	require.True(t, list.Providers[0].Available)
	_, err = f.service.List(t.Context(), f.sessionID, uuid.NewString())
	require.ErrorIs(t, err, ErrPermissionDenied)
	_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", "raw password")
	require.ErrorIs(t, err, auth.ErrInvalidCredentials)
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	_, err = f.pool.Exec(t.Context(), `update app_user set password_hash=null`)
	require.NoError(t, err)
	list, err = f.service.List(t.Context(), f.sessionID, f.userID)
	require.NoError(t, err)
	require.False(t, list.CanLink)
	f.service.publicBaseURL = ""
	list, err = f.service.List(t.Context(), f.sessionID, f.userID)
	require.NoError(t, err)
	require.False(t, list.Providers[0].Available)
}

func TestIdentityLinkPureOIDCRequiresRecentSessionAndExistingIdentity(t *testing.T) {
	f := newIdentityLinkFixture(t)
	_, err := f.pool.Exec(t.Context(), `update app_user set password_hash=null where id=$1`, f.userID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at) select id,'existing-subject',$1,clock_timestamp(),clock_timestamp() from oidc_provider where key='company'`, f.userID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into oidc_provider (id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at) select gen_random_uuid(),'second','Second',issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,true,clock_timestamp(),clock_timestamp() from oidc_provider where key='company'`)
	require.NoError(t, err)
	var secondID uuid.UUID
	require.NoError(t, f.pool.QueryRow(t.Context(), `select id from oidc_provider where key='second'`).Scan(&secondID))
	secondSecret, err := f.service.secrets.Seal(providerSecretPurpose, secondID.String(), []byte("client-secret"))
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `update oidc_provider set client_secret_ciphertext=$2 where id=$1`, secondID, secondSecret)
	require.NoError(t, err)

	list, err := f.service.List(t.Context(), f.sessionID, f.userID)
	require.NoError(t, err)
	require.True(t, list.CanLink)
	require.False(t, list.ReauthenticationRequired)

	start, err := f.service.Start(t.Context(), f.sessionID, f.userID, "second", "")
	require.NoError(t, err)
	f.protocol.claims.Nonce = f.protocol.nonce
	require.NoError(t, f.service.Callback(t.Context(), f.sessionID, "second", "code", f.protocol.state, start.BrowserBinding))
	require.Equal(t, 2, f.count(t, "external_identity"))
	require.Equal(t, 1, f.count(t, "audit_log"))
}

func TestIdentityLinkPureOIDCRejectsExpiredFutureAndUnlinkedSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		sql  string
		link bool
	}{
		{name: "expired", sql: `update session set created_at=clock_timestamp()-interval '5 minutes 1 microsecond' where id=$1`, link: true},
		{name: "future", sql: `update session set created_at=clock_timestamp()+interval '1 hour' where id=$1`, link: true},
		{name: "no existing identity", link: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			_, err := f.pool.Exec(t.Context(), `update app_user set password_hash=null where id=$1`, f.userID)
			require.NoError(t, err)
			if tc.link {
				_, err = f.pool.Exec(t.Context(), `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at) select id,'existing-subject',$1,clock_timestamp(),clock_timestamp() from oidc_provider where key='company'`, f.userID)
				require.NoError(t, err)
			}
			if tc.sql != "" {
				_, err = f.pool.Exec(t.Context(), tc.sql, f.sessionID)
				require.NoError(t, err)
			}
			list, err := f.service.List(t.Context(), f.sessionID, f.userID)
			require.NoError(t, err)
			require.Equal(t, tc.link, list.CanLink)
			require.Equal(t, tc.link, list.ReauthenticationRequired)
			_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", "")
			require.ErrorIs(t, err, ErrOIDCReauthenticationRequired)
			require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
		})
	}
}

// The handler must reject ambiguous framing and expose only the two public fields.
func TestIdentityLinkHandlerStrictStart(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `{"currentPassword":null}`, `{"currentPassword":1}`, `{"currentPassword":""}`, `{"currentPassword":"x","extra":1}`, `{"currentPassword":"x","currentPassword":"x"}`, `{"currentPassword":"x"}{}`, `{"currentPassword":"\ud800"}`, `{"currentPassword":"` + strings.Repeat("x", 8192) + `"}`} {
		t.Run(raw[:min(len(raw), 50)], func(t *testing.T) {
			h := NewIdentityLinkHandler(nil, true, nil)
			r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-MoeURL-Expected-User-ID", uuid.NewString())
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
			w := httptest.NewRecorder()
			h.Start(w, r)
			require.Equal(t, 200, w.Code)
			require.Contains(t, w.Body.String(), `"code":100001`)
			require.Empty(t, w.Result().Cookies())
		})
	}
	f := newIdentityLinkFixture(t)
	h := NewIdentityLinkHandler(f.service, true, nil)
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"currentPassword":" raw password "}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-MoeURL-Expected-User-ID", f.userID)
	r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessionID})
	r = withProviderKey(r, "company")
	w := httptest.NewRecorder()
	h.Start(w, r)
	require.Equal(t, 200, w.Code)
	var result struct {
		Code int
		Data map[string]any
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Zero(t, result.Code)
	require.Len(t, result.Data, 2)
	require.Contains(t, result.Data, "authorizationUrl")
	require.Contains(t, result.Data, "expiresAt")
	cookies := w.Result().Cookies()
	require.Len(t, cookies, 1)
	cookie := cookies[0]
	var cookieDigest []byte
	require.NoError(t, f.pool.QueryRow(t.Context(), `select browser_binding_hash from oidc_identity_link_attempt`).Scan(&cookieDigest))
	cookieHash := sha256.Sum256([]byte(cookie.Value))
	require.Equal(t, cookieHash[:], cookieDigest)
	require.True(t, cookie.HttpOnly)
	require.True(t, cookie.Secure)
	require.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	require.Equal(t, "/api/v1/account/oidc/company/link/callback", cookie.Path)
	require.NotContains(t, w.Body.String(), cookie.Value)
	require.NotContains(t, w.Body.String(), cookie.Name)
	f.protocol.claims.Nonce = f.protocol.nonce
	callback := withProviderKey(httptest.NewRequest("GET", "/?state="+f.protocol.state+"&code=code", nil), "company")
	callback.AddCookie(cookie)
	callback.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessionID})
	out := httptest.NewRecorder()
	h.Callback(out, callback)
	require.Equal(t, 303, out.Code)
	require.Equal(t, "/profile?oidcLinkResult=linked", out.Header().Get("Location"))
	require.Len(t, out.Result().Cookies(), 1)
	require.Equal(t, cookie.Name, out.Result().Cookies()[0].Name)
}

func withProviderKey(r *http.Request, key string) *http.Request {
	route := chi.NewRouteContext()
	route.URLParams.Add("providerKey", key)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, route))
}

// A real configured target makes an accidental group synchronization observable.
func configureIdentityLinkGroupMapping(t *testing.T, f *identityLinkFixture, externalValue string) {
	t.Helper()
	key := uuid.NewString()
	_, err := f.pool.Exec(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values(gen_random_uuid(),$1,'Mapped fixture','["short_link:use_intermediate"]',false,now(),now())`, key)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `update oidc_provider set group_mapping=jsonb_build_object('enabled',true,'claimName','groups','mappings',jsonb_build_array(jsonb_build_object('externalValue',$1::text,'groupKey',$2::text))),updated_at=clock_timestamp()`, externalValue, key)
	require.NoError(t, err)
}

// Missing correlation cookies must clear only that cookie and leave a valid attempt usable by its browser.
func TestIdentityLinkHandlerMissingCookiePreservesAttempt(t *testing.T) {
	f := newIdentityLinkFixture(t)
	start := f.start(t)
	handler := NewIdentityLinkHandler(f.service, false, nil)
	request := func(binding bool) *httptest.ResponseRecorder {
		r := withProviderKey(httptest.NewRequest("GET", "/?state="+f.protocol.state+"&code=code", nil), "company")
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessionID})
		if binding {
			r.AddCookie(&http.Cookie{Name: start.BindingCookieName, Value: start.BrowserBinding})
		}
		w := httptest.NewRecorder()
		handler.Callback(w, r)
		require.Equal(t, 303, w.Code)
		require.Len(t, w.Result().Cookies(), 1)
		require.Equal(t, start.BindingCookieName, w.Result().Cookies()[0].Name)
		require.Equal(t, -1, w.Result().Cookies()[0].MaxAge)
		return w
	}
	require.Equal(t, "/profile?oidcLinkResult=failed", request(false).Header().Get("Location"))
	require.Equal(t, 1, f.count(t, "oidc_identity_link_attempt"))
	require.Zero(t, f.protocol.exchangeCalls)
	require.Equal(t, "/profile?oidcLinkResult=linked", request(true).Header().Get("Location"))
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	require.Equal(t, 1, f.count(t, "external_identity"))
}
