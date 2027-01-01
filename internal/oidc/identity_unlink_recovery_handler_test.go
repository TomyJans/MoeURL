package oidc

import (
	"context"
	"errors"
	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type recoveryHandlerPort struct {
	prepare func(context.Context, string, string) (IdentityUnlinkRecoveryOperation, error)
	execute func(context.Context, string, string, string) (bool, error)
}

func (p recoveryHandlerPort) PrepareRecovery(c context.Context, s, u string) (IdentityUnlinkRecoveryOperation, error) {
	return p.prepare(c, s, u)
}
func (p recoveryHandlerPort) ExecuteRecovery(c context.Context, s, u, op string) (bool, error) {
	return p.execute(c, s, u, op)
}
func recoveryRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-MoeURL-Expected-User-ID", "00000000-0000-4000-8000-000000000001")
	r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "owner-session"})
	return r
}
func TestIdentityUnlinkRecoveryHandlerPrepare(t *testing.T) {
	called := false
	h := NewIdentityUnlinkRecoveryHandler(recoveryHandlerPort{
		prepare: func(_ context.Context, session, owner string) (IdentityUnlinkRecoveryOperation, error) {
			called = true
			require.Equal(t, "owner-session", session)
			require.Equal(t, "00000000-0000-4000-8000-000000000001", owner)
			return IdentityUnlinkRecoveryOperation{OperationID: uuid.MustParse("00000000-0000-4000-8000-000000000002"), ExpiresAt: time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC)}, nil
		},
		execute: func(context.Context, string, string, string) (bool, error) {
			t.Fatal("unexpected execute")
			return false, nil
		},
	}, false, nil)
	w := httptest.NewRecorder()
	h.Prepare(w, recoveryRequest(`{}`))
	require.True(t, called)
	require.Equal(t, 200, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Body.String(), `"operationId":"00000000-0000-4000-8000-000000000002"`)
	require.Contains(t, w.Body.String(), `"expiresAt":"2027-01-01T00:05:00Z"`)
}
func TestIdentityUnlinkRecoveryHandlerStrictBodyAndErrors(t *testing.T) {
	calls := 0
	h := NewIdentityUnlinkRecoveryHandler(recoveryHandlerPort{prepare: func(context.Context, string, string) (IdentityUnlinkRecoveryOperation, error) {
		calls++
		return IdentityUnlinkRecoveryOperation{}, nil
	}, execute: func(context.Context, string, string, string) (bool, error) { calls++; return true, nil }}, false, nil)
	for _, body := range []string{`{"owner":"x"}`, `{} {}`, `[]`} {
		w := httptest.NewRecorder()
		h.Prepare(w, recoveryRequest(body))
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), `"code":100001`)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	require.Zero(t, calls)
	h = NewIdentityUnlinkRecoveryHandler(recoveryHandlerPort{prepare: func(context.Context, string, string) (IdentityUnlinkRecoveryOperation, error) {
		return IdentityUnlinkRecoveryOperation{}, auth.ErrInvalidSession
	}, execute: func(context.Context, string, string, string) (bool, error) { return false, errors.New("db") }}, false, nil)
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{{`{}`, 401, `"code":110101`}, {`{"operationId":"00000000-0000-4000-8000-000000000002"}`, 500, `"code":900000`}} {
		w := httptest.NewRecorder()
		if tc.status == 401 {
			h.Prepare(w, recoveryRequest(tc.body))
		} else {
			h.Execute(w, recoveryRequest(tc.body))
		}
		require.Equal(t, tc.status, w.Code)
		require.Contains(t, w.Body.String(), tc.code)
		require.Empty(t, w.Result().Cookies())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
}
func TestIdentityUnlinkRecoveryHandlerExecuteReceipt(t *testing.T) {
	op := "00000000-0000-4000-8000-000000000002"
	h := NewIdentityUnlinkRecoveryHandler(recoveryHandlerPort{prepare: func(context.Context, string, string) (IdentityUnlinkRecoveryOperation, error) {
		t.Fatal("unexpected prepare")
		return IdentityUnlinkRecoveryOperation{}, nil
	}, execute: func(_ context.Context, s, u, got string) (bool, error) {
		require.Equal(t, "owner-session", s)
		require.Equal(t, "00000000-0000-4000-8000-000000000001", u)
		require.Equal(t, op, got)
		return true, nil
	}}, false, nil)
	w := httptest.NewRecorder()
	h.Execute(w, recoveryRequest(`{"operationId":"`+op+`"}`))
	require.Equal(t, 200, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Body.String(), `"recovered":true`)
	require.NotContains(t, w.Body.String(), "owner-session")
}
