package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// Start begins its transaction only after loading the provider snapshot.
// Pausing Begin lets the administrator commit before the provider lock is taken.
type linkStartBeginGate struct {
	identityLinkDatabase
	ready, release chan struct{}
}

func (d *linkStartBeginGate) Begin(ctx context.Context) (pgx.Tx, error) {
	close(d.ready)
	select {
	case <-d.release:
		return d.identityLinkDatabase.Begin(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func runLinkStartProviderChange(t *testing.T, f *identityLinkFixture, mutation string, start func()) {
	t.Helper()
	gate := &linkStartBeginGate{identityLinkDatabase: f.pool, ready: make(chan struct{}), release: make(chan struct{})}
	f.service.database = gate
	var once sync.Once
	release := func() { once.Do(func() { close(gate.release) }) }
	done := make(chan struct{})
	go func() {
		defer close(done)
		start()
	}()
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Start did not finish after releasing its transaction gate")
		}
	})
	select {
	case <-gate.ready:
	case <-done:
		t.Fatal("Start returned before reaching the provider lock boundary")
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not reach the provider lock boundary")
	}
	updated, err := f.pool.Exec(t.Context(), mutation)
	require.NoError(t, err)
	require.EqualValues(t, 1, updated.RowsAffected())
	release()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not finish after the provider update committed")
	}
}

var linkStartProviderChanges = []struct{ name, sql string }{
	{"disabled", `update oidc_provider set enabled=false where key='company'`},
	{"soft deleted", `update oidc_provider set deleted_at=clock_timestamp() where key='company'`},
	{"version changed", `update oidc_provider set updated_at=updated_at+interval '1 microsecond' where key='company'`},
}

func TestIdentityLinkStartProviderChangeBeforeLock(t *testing.T) {
	for _, tc := range linkStartProviderChanges {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			var result IdentityLinkStart
			var err error
			runLinkStartProviderChange(t, f, tc.sql, func() {
				result, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
			})
			require.ErrorIs(t, err, ErrProviderNotFound)
			require.Equal(t, IdentityLinkStart{}, result)
			require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
			require.Zero(t, f.count(t, "external_identity"))
			require.Zero(t, f.count(t, "audit_log"))
		})
	}
}

func identityLinkStartRequest(f *identityLinkFixture) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/account/oidc/company/link/start", strings.NewReader(`{"currentPassword":" raw password "}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-MoeURL-Expected-User-ID", f.userID)
	r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessionID})
	return withProviderKey(r, "company")
}

func TestIdentityLinkStartHandlerProviderChangeBeforeLock(t *testing.T) {
	for _, tc := range linkStartProviderChanges {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			var logs bytes.Buffer
			h := NewIdentityLinkHandler(f.service, true, slog.New(slog.NewJSONHandler(&logs, nil)))
			w := httptest.NewRecorder()
			r := identityLinkStartRequest(f)
			runLinkStartProviderChange(t, f, tc.sql, func() { h.Start(w, r) })
			require.Equal(t, http.StatusOK, w.Code)
			var body struct{ Code int }
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, 340101, body.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Empty(t, w.Result().Cookies())
			require.Empty(t, logs.String())
			require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
			require.Zero(t, f.count(t, "external_identity"))
			require.Zero(t, f.count(t, "audit_log"))
		})
	}
}

func TestIdentityLinkStartProviderLockDatabaseErrorRemainsInfrastructure(t *testing.T) {
	f := newIdentityLinkFixture(t)
	fault := errors.New("private database read failure")
	f.service.database = &linkFaultDB{identityLinkDatabase: f.pool, pattern: "GetEnabledOIDCProviderForUpdateByKey", err: fault}
	_, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
	require.ErrorIs(t, err, fault)
	require.NotErrorIs(t, err, ErrProviderNotFound)
	var logs bytes.Buffer
	h := NewIdentityLinkHandler(f.service, true, slog.New(slog.NewJSONHandler(&logs, nil)))
	w := httptest.NewRecorder()
	h.Start(w, identityLinkStartRequest(f))
	require.Equal(t, http.StatusInternalServerError, w.Code)
	var body struct{ Code int }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, 900000, body.Code)
	require.Empty(t, w.Result().Cookies())
	require.Contains(t, logs.String(), `"category":"infrastructure"`)
	require.NotContains(t, logs.String(), fault.Error())
	require.NotContains(t, w.Body.String(), fault.Error())
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	require.Zero(t, f.count(t, "external_identity"))
	require.Zero(t, f.count(t, "audit_log"))
}
