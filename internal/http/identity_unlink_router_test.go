package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	apphttp "github.com/TomyJan/MoeURL/internal/http"
	"github.com/stretchr/testify/require"
)

type unlinkRouterPort struct{ calls int }

func (p *unlinkRouterPort) Unlink(_ context.Context, session, owner, provider, password string) error {
	if session != "owner-session" || owner != "00000000-0000-4000-8000-000000000001" || provider != "company" || password != " local password " {
		panic("unexpected unlink router input")
	}
	p.calls++
	return nil
}

func TestIdentityUnlinkRouteDispatchOriginAndCookie(t *testing.T) {
	port := &unlinkRouterPort{}
	router := apphttp.NewRouter(apphttp.Dependencies{OIDCIdentityUnlink: port, PublicBaseURL: "https://links.example.test", SecureCookies: true})
	for _, origin := range []string{"https://evil.example.test", "https://links.example.test"} {
		r := httptest.NewRequest(http.MethodPost, "http://internal-proxy/api/v1/account/oidc/company/unlink", strings.NewReader(`{"currentPassword":" local password "}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("X-MoeURL-Expected-User-ID", "00000000-0000-4000-8000-000000000001")
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "owner-session"})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		if origin == "https://evil.example.test" {
			require.Contains(t, w.Body.String(), `"code":100001`)
			require.Zero(t, port.calls)
			require.Empty(t, w.Result().Cookies())
		} else {
			require.Contains(t, w.Body.String(), `"unlinked":true`)
			require.Equal(t, 1, port.calls)
			require.Empty(t, w.Result().Cookies())
		}
	}
}
