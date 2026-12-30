package oidc

import (
	"bytes"
	"context"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type linkPasswordHook struct {
	base  CurrentPasswordProver
	after func()
	id    string
}

func (p linkPasswordHook) VerifyCurrentPassword(ctx context.Context, session, password string) (string, error) {
	id, err := p.base.VerifyCurrentPassword(ctx, session, password)
	if p.after != nil {
		p.after()
	}
	if p.id != "" {
		id = p.id
	}
	return id, err
}
func TestIdentityLinkStartRechecksProofAndAdmission(t *testing.T) {
	t.Run("input and exact actor", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		for _, id := range []string{"bad", uuid.Nil.String()} {
			_, err := f.service.List(t.Context(), f.sessionID, id)
			require.ErrorIs(t, err, ErrInvalidInput)
		}
		_, err := f.service.List(t.Context(), "", f.userID)
		require.ErrorIs(t, err, auth.ErrInvalidSession)
		_, err = f.service.List(t.Context(), "missing", f.userID)
		require.ErrorIs(t, err, auth.ErrInvalidSession)
		_, err = f.service.Start(t.Context(), f.sessionID, uuid.NewString(), "company", " raw password ")
		require.ErrorIs(t, err, ErrPermissionDenied)
		f.service.passwords = linkPasswordHook{base: f.service.passwords, id: uuid.NewString()}
		_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
		require.ErrorIs(t, err, ErrPermissionDenied)
		require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	})
	t.Run("separate start and callback capacity", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		for range cap(f.service.startSlots) {
			f.service.startSlots <- struct{}{}
		}
		_, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
		require.ErrorIs(t, err, auth.ErrLoginRateLimited)
		for range cap(f.service.callbackSlots) {
			f.service.callbackSlots <- struct{}{}
		}
		require.ErrorIs(t, f.service.Callback(t.Context(), f.sessionID, "company", "code", "state", "browser"), auth.ErrLoginRateLimited)
		require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	})
	for _, size := range []int{0, 32, 64, 96} {
		t.Run("random "+string(rune('0'+size/32)), func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			f.service.random = bytes.NewReader(make([]byte, size))
			_, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
			require.Error(t, err)
			require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
		})
	}
	t.Run("encryption fails", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		f.service.secrets.random = errorReader{}
		_, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
		require.ErrorIs(t, err, ErrSecretUnavailable)
		require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	})
	for _, query := range []string{`update session set revoked_at=clock_timestamp()`, `update app_user set password_hash=null`, `update oidc_provider set updated_at=updated_at+interval '1 microsecond'`} {
		t.Run(query, func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			f.service.passwords = linkPasswordHook{base: f.service.passwords, after: func() { _, err := f.pool.Exec(t.Context(), query); require.NoError(t, err) }}
			_, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
			if query == `update oidc_provider set updated_at=updated_at+interval '1 microsecond'` {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
			}
		})
	}
	t.Run("runtime and provider unavailable", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		_, err := f.service.Start(t.Context(), f.sessionID, f.userID, "missing", " raw password ")
		require.ErrorIs(t, err, ErrProviderNotFound)
		f.service.publicBaseURL = ""
		_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
		require.ErrorIs(t, err, ErrRuntimeUnavailable)
	})
	t.Run("directory corrupt provider stays unavailable", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		_, err := f.pool.Exec(t.Context(), `update oidc_provider set client_secret_ciphertext='\x01'`)
		require.NoError(t, err)
		list, err := f.service.List(t.Context(), f.sessionID, f.userID)
		require.NoError(t, err)
		require.False(t, list.Providers[0].Available)
	})
}
