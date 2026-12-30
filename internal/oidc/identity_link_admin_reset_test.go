package oidc

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/user"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func resetIdentityLinkPassword(t *testing.T, f *identityLinkFixture) {
	t.Helper()
	adminID := uuid.NewString()
	permissions, err := json.Marshal(permission.AdminPermissions)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), "insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values(gen_random_uuid(),'admin','Admin',$1::jsonb,true,now(),now())", string(permissions))
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), "insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) select $1,$2,'Admin','unused',id,'active',false,now(),now() from user_group where key='admin'", adminID, "reset-admin-"+adminID)
	require.NoError(t, err)
	service := user.NewService(f.pool, permission.NewService())
	require.NoError(t, service.ResetPassword(t.Context(), auth.CurrentUser{ID: adminID, GroupKey: permission.GroupAdmin}, user.ResetPasswordInput{ID: f.userID, Password: "replacement password"}))
}

func requireNoIdentityLinkAudit(t *testing.T, f *identityLinkFixture) {
	t.Helper()
	var count int
	require.NoError(t, f.pool.QueryRow(t.Context(), "select count(*) from audit_log where action='credential_change' and 'external_identity'=any(changed_fields)").Scan(&count))
	require.Zero(t, count)
}

func TestIdentityLinkAdminPasswordResetRejectsCallbackAfterExchange(t *testing.T) {
	f := newIdentityLinkFixture(t)
	start := f.start(t)
	f.service.protocol = &linkProtocolHook{base: f.protocol, hook: func() { resetIdentityLinkPassword(t, f) }}
	require.ErrorIs(t, f.callback(t, start), auth.ErrInvalidSession)
	require.Equal(t, 1, f.protocol.exchangeCalls)
	require.Zero(t, f.count(t, "external_identity"))
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	requireNoIdentityLinkAudit(t, f)
}

type identityLinkPasswordProofGate struct {
	base    CurrentPasswordProver
	proved  chan struct{}
	release chan struct{}
}

func (g *identityLinkPasswordProofGate) VerifyCurrentPassword(ctx context.Context, sessionID, password string) (string, error) {
	id, err := g.base.VerifyCurrentPassword(ctx, sessionID, password)
	if err != nil {
		return "", err
	}
	close(g.proved)
	select {
	case <-g.release:
		return id, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestIdentityLinkAdminPasswordResetRejectsStartAfterPasswordProof(t *testing.T) {
	f := newIdentityLinkFixture(t)
	gate := &identityLinkPasswordProofGate{base: f.service.passwords, proved: make(chan struct{}), release: make(chan struct{})}
	f.service.passwords = gate
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(gate.release) }) }
	type result struct {
		start IdentityLinkStart
		err   error
	}
	results := make(chan result, 1)
	done := make(chan struct{})
	go func() {
		start, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
		results <- result{start, err}
		close(done)
	}()
	t.Cleanup(func() {
		release()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("start did not stop after proof gate release")
		}
	})
	select {
	case <-gate.proved:
	case <-time.After(10 * time.Second):
		t.Fatal("real password proof did not complete")
	}
	resetIdentityLinkPassword(t, f)
	release()
	select {
	case got := <-results:
		require.ErrorIs(t, got.err, auth.ErrInvalidSession)
		require.Empty(t, got.start.AuthorizationURL)
	case <-time.After(10 * time.Second):
		t.Fatal("start did not finish")
	}
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	require.Zero(t, f.count(t, "external_identity"))
	requireNoIdentityLinkAudit(t, f)
}

func TestIdentityLinkAdminPasswordResetKeepsEarlierCommittedBinding(t *testing.T) {
	f := newIdentityLinkFixture(t)
	start := f.start(t)
	require.NoError(t, f.callback(t, start))
	resetIdentityLinkPassword(t, f)
	require.Equal(t, 1, f.count(t, "external_identity"))
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	var bindingAudits, liveSessions int
	require.NoError(t, f.pool.QueryRow(t.Context(), "select count(*) from audit_log where action='credential_change' and 'external_identity'=any(changed_fields)").Scan(&bindingAudits))
	require.Equal(t, 1, bindingAudits)
	require.NoError(t, f.pool.QueryRow(t.Context(), "select count(*) from session where user_id=$1 and revoked_at is null", f.userID).Scan(&liveSessions))
	require.Zero(t, liveSessions)
}
