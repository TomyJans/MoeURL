package http_test

import (
	"context"
	"github.com/TomyJan/MoeURL/internal/auth"
	apphttp "github.com/TomyJan/MoeURL/internal/http"
	"github.com/TomyJan/MoeURL/internal/oidc"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type unlinkRecoveryRouterPort struct{ calls []string }

func (p *unlinkRecoveryRouterPort) PrepareRecovery(_ context.Context, session, owner string) (oidc.IdentityUnlinkRecoveryOperation, error) {
	p.calls = append(p.calls, "prepare:"+session+":"+owner)
	return oidc.IdentityUnlinkRecoveryOperation{OperationID: uuid.MustParse("00000000-0000-4000-8000-000000000002"), ExpiresAt: time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC)}, nil
}
func (p *unlinkRecoveryRouterPort) ExecuteRecovery(_ context.Context, session, owner, op string) (bool, error) {
	p.calls = append(p.calls, "execute:"+session+":"+owner+":"+op)
	return true, nil
}
func TestIdentityUnlinkRecoveryRoutesDispatchAndRemainNoStore(t *testing.T) {
	port := &unlinkRecoveryRouterPort{}
	router := apphttp.NewRouter(apphttp.Dependencies{OIDCUnlinkRecovery: port, SecureCookies: true})
	for _, tc := range []struct{ path, body, want string }{{"/api/v1/account/oidc/unlink/recovery/prepare", `{}`, "operationId"}, {"/api/v1/account/oidc/unlink/recovery/execute", `{"operationId":"00000000-0000-4000-8000-000000000002"}`, "recovered"}} {
		r := httptest.NewRequest(http.MethodPost, "https://links.example.test"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-MoeURL-Expected-User-ID", "00000000-0000-4000-8000-000000000001")
		r.Header.Set("Origin", "https://links.example.test")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "owner-session"})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Contains(t, w.Body.String(), tc.want)
	}
	require.Len(t, port.calls, 2)
}
func TestIdentityUnlinkRecoveryRoutesAreAbsentWithoutService(t *testing.T) {
	router := apphttp.NewRouter()
	for _, path := range []string{"/api/v1/account/oidc/unlink/recovery/prepare", "/api/v1/account/oidc/unlink/recovery/execute"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
		require.NotContains(t, w.Body.String(), "operationId")
		require.NotContains(t, w.Body.String(), "recovered")
	}
}

func TestIdentityUnlinkRecoveryRoutesRejectCrossOriginWithoutServiceCall(t *testing.T) {
	port := &unlinkRecoveryRouterPort{}
	router := apphttp.NewRouter(apphttp.Dependencies{OIDCUnlinkRecovery: port, SecureCookies: true})
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/account/oidc/unlink/recovery/prepare", "{}"},
		{"/api/v1/account/oidc/unlink/recovery/execute", "{\"operationId\":\"00000000-0000-4000-8000-000000000002\"}"},
	} {
		r := httptest.NewRequest(http.MethodPost, "https://links.example.test"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://evil.example.test")
		r.Header.Set("Sec-Fetch-Site", "same-site")
		r.Header.Set("X-MoeURL-Expected-User-ID", "00000000-0000-4000-8000-000000000001")
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "owner-session"})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), "\"code\":100001")
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Empty(t, w.Result().Cookies())
	}
	require.Empty(t, port.calls)
}
