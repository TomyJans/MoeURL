package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/stretchr/testify/require"
)

type identityUnlinkPortFunc func(context.Context, string, string, string, string) error

func (f identityUnlinkPortFunc) Unlink(ctx context.Context, session, expected, provider, password string) error {
	return f(ctx, session, expected, provider, password)
}

func TestIdentityUnlinkHandlerPreservesPasswordAndOwner(t *testing.T) {
	for _, password := range []string{"  raw password \t", strings.Repeat("\"", 4096), strings.Repeat("\x00", 4096), strings.Repeat("界", 1365) + "a"} {
		raw, err := json.Marshal(map[string]string{"currentPassword": password})
		require.NoError(t, err)
		calls := 0
		h := NewIdentityUnlinkHandler(identityUnlinkPortFunc(func(_ context.Context, session, expected, provider, gotPassword string) error {
			calls++
			require.Equal(t, "session", session)
			require.Equal(t, "00000000-0000-0000-0000-000000000101", expected)
			require.Equal(t, "company", provider)
			require.Equal(t, password, gotPassword)
			return nil
		}), nil)
		r := withProviderKey(linkRequest(t, "POST", "/", string(raw)), "company")
		w := httptest.NewRecorder()
		h.Unlink(w, r)
		require.Equal(t, 1, calls)
		require.Equal(t, http.StatusOK, w.Code)
		require.JSONEq(t, "{\"code\":0,\"message\":\"OK\",\"data\":{\"unlinked\":true},\"meta\":{}}", w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Empty(t, w.Header().Values("Set-Cookie"))
	}
}

func TestIdentityUnlinkHandlerRejectsMalformedBody(t *testing.T) {
	for _, raw := range []string{
		"{}", "null", "[]", "{\"currentPassword\":null}", "{\"currentPassword\":1}", "{\"currentPassword\":\"\"}",
		"{\"currentPassword\":\"x\",\"currentPassword\":\"y\"}", "{\"currentPassword\":\"x\",\"owner\":\"other\"}",
		"{\"currentPassword\":\"x\",\"subject\":\"other\"}", "{\"currentPassword\":\"x\"} {}",
		"{\"currentPassword\":\"x\",}", "{\"currentPassword\":", "{\"currentPassword\":\"\\ud800\"}", "{\"currentPassword\":\"\\udc00\"}",
		"{\"currentPassword\":\"" + string([]byte{255}) + "\"}",
		"{\"currentPassword\":\"" + strings.Repeat("a", 4097) + "\"}",
		"{\"currentPassword\":\"" + strings.Repeat("界", 1366) + "\"}",
		"{\"currentPassword\":\"x\"}" + strings.Repeat(" ", 32<<10),
	} {
		t.Run(raw[:min(len(raw), 60)], func(t *testing.T) {
			calls := 0
			h := NewIdentityUnlinkHandler(identityUnlinkPortFunc(func(context.Context, string, string, string, string) error { calls++; return nil }), nil)
			w := httptest.NewRecorder()
			h.Unlink(w, linkRequest(t, "POST", "/", raw))
			require.Zero(t, calls)
			require.Equal(t, http.StatusOK, w.Code)
			require.Contains(t, w.Body.String(), "\"code\":100001")
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Empty(t, w.Header().Values("Set-Cookie"))
		})
	}
}

func TestIdentityUnlinkHandlerStrictTransport(t *testing.T) {
	canonical := "00000000-0000-0000-0000-000000000101"
	for _, tc := range []struct {
		name         string
		change       func(*http.Request)
		status, code int
	}{
		{"missing expected", func(r *http.Request) { r.Header.Del("X-MoeURL-Expected-User-ID") }, 200, 100001},
		{"duplicate expected", func(r *http.Request) { r.Header.Add("X-MoeURL-Expected-User-ID", canonical) }, 200, 100001},
		{"combined expected", func(r *http.Request) { r.Header.Set("X-MoeURL-Expected-User-ID", canonical+","+canonical) }, 200, 100001},
		{"empty expected", func(r *http.Request) { r.Header.Set("X-MoeURL-Expected-User-ID", "") }, 200, 100001},
		{"noncanonical expected", func(r *http.Request) { r.Header.Set("X-MoeURL-Expected-User-ID", "00000000000000000000000000000101") }, 200, 100001},
		{"upper expected", func(r *http.Request) {
			r.Header.Set("X-MoeURL-Expected-User-ID", "00000000-0000-0000-0000-000000000ABC")
		}, 200, 100001},
		{"zero expected", func(r *http.Request) {
			r.Header.Set("X-MoeURL-Expected-User-ID", "00000000-0000-0000-0000-000000000000")
		}, 200, 100001},
		{"missing Cookie", func(r *http.Request) { r.Header.Del("Cookie") }, 401, 110101},
		{"empty Cookie", func(r *http.Request) { r.Header.Set("Cookie", auth.SessionCookieName+"=") }, 401, 110101},
		{"non JSON", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 200, 100001},
		{"query", func(r *http.Request) { r.URL.RawQuery = "owner=other" }, 200, 100001},
		{"empty query", func(r *http.Request) { r.URL.ForceQuery = true }, 200, 100001},
		{"read failure", func(r *http.Request) { r.Body = io.NopCloser(iotest.ErrReader(errors.New("PRIVATE-reader"))) }, 200, 100001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := linkRequest(t, "POST", "/", "{\"currentPassword\":\"x\"}")
			tc.change(r)
			w := httptest.NewRecorder()
			NewIdentityUnlinkHandler(nil, nil).Unlink(w, r)
			require.Equal(t, tc.status, w.Code)
			var body struct{ Code int }
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, tc.code, body.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Empty(t, w.Header().Values("Set-Cookie"))
		})
	}
}

func TestIdentityUnlinkHandlerWireBoundary(t *testing.T) {
	raw := "{\"currentPassword\":\"x\"}"
	raw += strings.Repeat(" ", (32<<10)-len(raw))
	for _, tc := range []struct {
		raw   string
		calls int
	}{{raw, 1}, {raw + " ", 0}} {
		calls := 0
		h := NewIdentityUnlinkHandler(identityUnlinkPortFunc(func(context.Context, string, string, string, string) error { calls++; return nil }), nil)
		w := httptest.NewRecorder()
		h.Unlink(w, linkRequest(t, "POST", "/", tc.raw))
		require.Equal(t, tc.calls, calls)
		require.Equal(t, http.StatusOK, w.Code)
		require.Empty(t, w.Header().Values("Set-Cookie"))
	}
}

func TestIdentityUnlinkHandlerErrorsNeverChangeCookie(t *testing.T) {
	for _, tc := range []struct {
		err          error
		status, code int
	}{
		{ErrInvalidInput, 200, 100001}, {auth.ErrInvalidPasswordInput, 200, 100001},
		{auth.ErrInvalidCredentials, 200, 110101}, {auth.ErrLoginRateLimited, 200, 110103},
		{auth.ErrLoginMethodUnavailable, 200, 110104}, {auth.ErrPasswordUnavailable, 200, 110105},
		{ErrPermissionDenied, 200, 120001}, {ErrProviderNotFound, 200, 340101},
		{ErrIdentityLinkConflict, 200, 340106}, {auth.ErrInvalidSession, 401, 110101},
		{errors.New("PRIVATE subject email password session database"), 500, 900000},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			var logs bytes.Buffer
			h := NewIdentityUnlinkHandler(identityUnlinkPortFunc(func(context.Context, string, string, string, string) error { return tc.err }), slog.New(slog.NewJSONHandler(&logs, nil)))
			w := httptest.NewRecorder()
			h.Unlink(w, linkRequest(t, "POST", "/", "{\"currentPassword\":\"PRIVATE-password\"}"))
			require.Equal(t, tc.status, w.Code)
			var body struct {
				Code int
				Data any
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, tc.code, body.Code)
			require.Nil(t, body.Data)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Empty(t, w.Header().Values("Set-Cookie"))
			require.NotContains(t, w.Body.String(), "PRIVATE")
			require.NotContains(t, logs.String(), "PRIVATE")
			if tc.status == 500 {
				var entry map[string]any
				require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
				require.Equal(t, "oidc_identity_unlink_failed", entry["msg"])
				require.Equal(t, "infrastructure", entry["category"])
				require.Len(t, entry, 5)
			} else {
				require.Empty(t, logs.String())
			}
		})
	}
}
