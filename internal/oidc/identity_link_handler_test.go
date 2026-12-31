package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

type identityLinkPortReply struct{ err error }

func (p identityLinkPortReply) List(context.Context, string, string) (IdentityLinkList, error) {
	return IdentityLinkList{CanLink: true, Providers: []IdentityLinkProvider{{Key: "company", DisplayName: "Company", Available: true, Linked: true}}}, p.err
}
func (p identityLinkPortReply) Start(context.Context, string, string, string, string) (IdentityLinkStart, error) {
	return IdentityLinkStart{}, p.err
}
func (p identityLinkPortReply) Callback(context.Context, string, string, string, string, string) error {
	return p.err
}
func linkRequest(t *testing.T, method, path, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-MoeURL-Expected-User-ID", "00000000-0000-0000-0000-000000000101")
	r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
	return r
}
func TestIdentityLinkHandlerDirectoryFraming(t *testing.T) {
	h := NewIdentityLinkHandler(identityLinkPortReply{}, false, nil)
	for _, tc := range []struct {
		name, path   string
		header       []string
		cookie       bool
		status, code int
	}{
		{"success", "/", []string{"00000000-0000-0000-0000-000000000101"}, true, 200, 0},
		{"missing", "/", nil, true, 200, 100001}, {"duplicate", "/", []string{"00000000-0000-0000-0000-000000000101", "00000000-0000-0000-0000-000000000101"}, true, 200, 100001},
		{"invalid UUID", "/", []string{"bad"}, true, 200, 100001}, {"zero UUID", "/", []string{uuid.Nil.String()}, true, 200, 100001},
		{"noncanonical UUID", "/", []string{"00000000000000000000000000000101"}, true, 200, 100001},
		{"no session", "/", []string{"00000000-0000-0000-0000-000000000101"}, false, 401, 110101},
		{"query", "/?a=1", []string{"00000000-0000-0000-0000-000000000101"}, true, 200, 100001},
		{"empty query", "/?", []string{"00000000-0000-0000-0000-000000000101"}, true, 200, 100001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", tc.path, nil)
			r.Header[http.CanonicalHeaderKey("X-MoeURL-Expected-User-ID")] = tc.header
			if tc.cookie {
				r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
			}
			w := httptest.NewRecorder()
			h.List(w, r)
			require.Equal(t, tc.status, w.Code)
			var body struct {
				Code int
				Data map[string]json.RawMessage
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, tc.code, body.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			if tc.code == 0 {
				require.Len(t, body.Data, 4)
				var providers []map[string]any
				require.NoError(t, json.Unmarshal(body.Data["providers"], &providers))
				require.Len(t, providers[0], 4)
			}
		})
	}
}
func TestIdentityLinkHandlerErrorsAreSanitized(t *testing.T) {
	for _, tc := range []struct {
		err          error
		status, code int
	}{
		{ErrInvalidInput, 200, 100001}, {auth.ErrInvalidPasswordInput, 200, 100001}, {ErrPermissionDenied, 200, 120001}, {auth.ErrInvalidSession, 401, 110101}, {auth.ErrInvalidCredentials, 200, 110101}, {auth.ErrLoginRateLimited, 200, 110103}, {auth.ErrPasswordUnavailable, 200, 110105}, {ErrProviderNotFound, 200, 340101}, {ErrRuntimeUnavailable, 200, 340104}, {ErrSecretUnavailable, 200, 340104}, {ErrIdentityLinkConflict, 200, 340106}, {ErrIdentityNotAllowed, 200, 340107}, {ErrOIDCReauthenticationRequired, 200, 340108}, {errors.New("SENSITIVE secret subject email upstream"), 500, 900000},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			var logs bytes.Buffer
			h := NewIdentityLinkHandler(identityLinkPortReply{tc.err}, false, slog.New(slog.NewJSONHandler(&logs, nil)))
			for _, method := range []string{"GET", "POST"} {
				r := linkRequest(t, method, "/", `{"currentPassword":"raw secret"}`)
				w := httptest.NewRecorder()
				if method == "GET" {
					h.List(w, r)
				} else {
					h.Start(w, r)
				}
				require.Equal(t, tc.status, w.Code)
				var body struct{ Code int }
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
				require.Equal(t, tc.code, body.Code)
				require.Empty(t, w.Result().Cookies())
				require.NotContains(t, w.Body.String(), "SENSITIVE")
				require.NotContains(t, logs.String(), "SENSITIVE")
				require.NotContains(t, logs.String(), "raw secret")
			}
		})
	}
}
func TestIdentityLinkHandlerCallbackResultsAndCookieIsolation(t *testing.T) {
	for _, tc := range []struct {
		err    error
		result string
	}{{nil, "linked"}, {ErrIdentityLinkConflict, "conflict"}, {ErrIdentityNotAllowed, "not_allowed"}, {auth.ErrPasswordUnavailable, "not_allowed"}, {auth.ErrInvalidSession, "session_expired"}, {ErrLoginFailed, "failed"}, {ErrOIDCReauthenticationRequired, "reauthentication_required"}} {
		h := NewIdentityLinkHandler(identityLinkPortReply{tc.err}, false, nil)
		r := withProviderKey(httptest.NewRequest("GET", "/?state=private-state&code=private-code&returnTo=https://evil.example", nil), "company")
		w := httptest.NewRecorder()
		h.Callback(w, r)
		require.Equal(t, 303, w.Code)
		require.Equal(t, "/profile?oidcLinkResult="+tc.result, w.Header().Get("Location"))
		cookies := w.Result().Cookies()
		require.Len(t, cookies, 1)
		require.NotEqual(t, auth.SessionCookieName, cookies[0].Name)
		require.Equal(t, -1, cookies[0].MaxAge)
		require.Equal(t, "/api/v1/account/oidc/company/link/callback", cookies[0].Path)
	}
}
func TestIdentityLinkHandlerRejectsMalformedStartTransport(t *testing.T) {
	for _, raw := range []string{`{"currentPassword":`, `{"currentPassword":"x",}`, `{"currentPassword":"x"`, `{"currentPassword" `, `{"currentPassword":"x","`, `{"currentPassword":"x"}x`, "{\"currentPassword\":\"" + string([]byte{255}) + "\"}", `{"currentPassword":"` + strings.Repeat("a", 4097) + `"}`} {
		r := linkRequest(t, "POST", "/", raw)
		w := httptest.NewRecorder()
		NewIdentityLinkHandler(nil, false, nil).Start(w, r)
		require.Contains(t, w.Body.String(), `"code":100001`)
	}
	for _, tc := range []struct{ kind, path string }{{"text/plain", "/"}, {"application/json", "/?x=1"}, {"application/json", "/?"}} {
		r := linkRequest(t, "POST", tc.path, `{"currentPassword":"x"}`)
		r.Header.Set("Content-Type", tc.kind)
		w := httptest.NewRecorder()
		NewIdentityLinkHandler(nil, false, nil).Start(w, r)
		require.Contains(t, w.Body.String(), `"code":100001`)
	}
	r := linkRequest(t, "POST", "/", `{}`)
	r.Body = io.NopCloser(iotest.ErrReader(errors.New("reader failure")))
	w := httptest.NewRecorder()
	NewIdentityLinkHandler(nil, false, nil).Start(w, r)
	require.Contains(t, w.Body.String(), `"code":100001`)
}

func TestIdentityLinkHandlerStartMissingExpectedHeader(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"currentPassword":"raw"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	NewIdentityLinkHandler(nil, false, nil).Start(w, r)
	require.Contains(t, w.Body.String(), `"code":100001`)
	require.Empty(t, w.Result().Cookies())
}

// TestIdentityLinkStartEscapedPasswordBoundary preserves the complete legacy byte range after JSON escaping.
func TestIdentityLinkStartEscapedPasswordBoundary(t *testing.T) {
	for _, tc := range []struct{ name, password string }{
		{"backslashes", strings.Repeat("\\", 4096)},
		{"control bytes", strings.Repeat("\x00", 4096)},
		{"escaped HTML ASCII", strings.Repeat("<", 4096)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]string{"currentPassword": tc.password})
			require.NoError(t, err)
			require.Greater(t, len(raw), 8<<10)
			require.Less(t, len(raw), 32<<10)
			got, err := decodeIdentityLinkStart(httptest.NewRecorder(), linkRequest(t, "POST", "/", string(raw)))
			require.NoError(t, err)
			require.Equal(t, tc.password, got)
		})
	}
	t.Run("explicit Unicode ASCII escapes", func(t *testing.T) {
		raw := "{\"currentPassword\":\"" + strings.Repeat("\\u0061", 4096) + "\"}"
		got, err := decodeIdentityLinkStart(httptest.NewRecorder(), linkRequest(t, "POST", "/", raw))
		require.NoError(t, err)
		require.Equal(t, strings.Repeat("a", 4096), got)
	})
	t.Run("bounded body", func(t *testing.T) {
		raw := "{\"currentPassword\":\"x\"}"
		raw += strings.Repeat(" ", (32<<10)-len(raw))
		got, err := decodeIdentityLinkStart(httptest.NewRecorder(), linkRequest(t, "POST", "/", raw))
		require.NoError(t, err)
		require.Equal(t, "x", got)
		_, err = decodeIdentityLinkStart(httptest.NewRecorder(), linkRequest(t, "POST", "/", raw+" "))
		require.ErrorIs(t, err, ErrInvalidInput)
	})
}

// TestIdentityLinkCallbackLogsOnlyInfrastructureTypes keeps callback diagnostics bounded and credential-free.
func TestIdentityLinkCallbackLogsOnlyInfrastructureTypes(t *testing.T) {
	privateError := errors.New("PRIVATE-error subject=alice email=alice@example.test token=secret upstream-body")
	for _, tc := range []struct {
		name, key string
		err       error
	}{
		{"unknown", "company", privateError},
		{"wrapped unknown", "company", fmt.Errorf("PRIVATE-wrapper: %w", privateError)},
		{"PostgreSQL", "company", &pgconn.PgError{Code: "XX000", Message: privateError.Error(), Detail: "PRIVATE-database-detail"}},
		{"invalid provider key", "PRIVATE-provider@example.test", privateError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			h := NewIdentityLinkHandler(identityLinkPortReply{tc.err}, false, slog.New(slog.NewJSONHandler(&logs, nil)))
			r := withProviderKey(httptest.NewRequest("GET", "/callback?state=PRIVATE-state&code=PRIVATE-code&error_description=PRIVATE-upstream", nil), tc.key)
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "PRIVATE-session"})
			r.AddCookie(&http.Cookie{Name: identityLinkCookieName("PRIVATE-state"), Value: "PRIVATE-browser"})
			w := httptest.NewRecorder()
			h.Callback(w, r)
			require.Equal(t, http.StatusSeeOther, w.Code)
			require.Equal(t, "/profile?oidcLinkResult=failed", w.Header().Get("Location"))
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Len(t, w.Result().Cookies(), 1)
			require.NotEqual(t, auth.SessionCookieName, w.Result().Cookies()[0].Name)
			require.Equal(t, -1, w.Result().Cookies()[0].MaxAge)
			require.NotContains(t, logs.String(), "PRIVATE-")
			require.NotContains(t, logs.String(), "alice")
			require.NotContains(t, w.Body.String(), "PRIVATE-")
			var entry map[string]any
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
			require.Equal(t, "oidc_request_failed", entry["msg"])
			require.Equal(t, "identity_link_callback", entry["operation"])
			require.Equal(t, fmt.Sprintf("%T", tc.err), entry["error_type"])
			require.Contains(t, entry, "request_id")
			if tc.key == "company" {
				require.Equal(t, "company", entry["provider_key"])
				require.Len(t, entry, 7)
			} else {
				require.NotContains(t, entry, "provider_key")
				require.Len(t, entry, 6)
			}
		})
	}
	for _, err := range []error{nil, ErrIdentityLinkConflict, ErrIdentityNotAllowed, auth.ErrPasswordUnavailable, auth.ErrInvalidSession, ErrLoginFailed, auth.ErrLoginRateLimited, ErrProviderNotFound, ErrRuntimeUnavailable, ErrSecretUnavailable} {
		t.Run(fmt.Sprintf("business rejection %v", err), func(t *testing.T) {
			var logs bytes.Buffer
			h := NewIdentityLinkHandler(identityLinkPortReply{err}, false, slog.New(slog.NewJSONHandler(&logs, nil)))
			w := httptest.NewRecorder()
			h.Callback(w, withProviderKey(httptest.NewRequest("GET", "/callback", nil), "company"))
			require.Equal(t, http.StatusSeeOther, w.Code)
			require.Empty(t, logs.String())
		})
	}
}
