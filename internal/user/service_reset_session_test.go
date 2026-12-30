package user_test

import (
	"context"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/user"
	"github.com/stretchr/testify/require"
)

func TestServiceResetPasswordRevokesOnlyTargetSessions(t *testing.T) {
	for _, self := range []bool{false, true} {
		name := "another user"
		if self {
			name = "administrator self reset"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pool := userTestPool(t, ctx)
			insertUserGroup(t, ctx, pool, "admin", permission.AdminPermissions)
			insertUserGroup(t, ctx, pool, "user", permission.UserPermissions)
			oldHash, err := auth.HashPassword("old-password")
			require.NoError(t, err)
			adminID := insertAppUser(t, ctx, pool, "reset-admin", oldHash, "Admin", "admin", "active", false)
			targetID := adminID
			if !self {
				targetID = insertAppUser(t, ctx, pool, "reset-target", oldHash, "Target", "user", "active", false)
			}
			otherID := insertAppUser(t, ctx, pool, "reset-other", oldHash, "Other", "user", "active", false)
			sessions := auth.NewSessionService(pool, time.Hour)
			_, err = sessions.Create(ctx, targetID)
			require.NoError(t, err)
			_, err = sessions.Create(ctx, targetID)
			require.NoError(t, err)
			other, err := sessions.Create(ctx, otherID)
			require.NoError(t, err)
			service := user.NewService(pool, permission.NewService())
			require.NoError(t, service.ResetPassword(ctx, auth.CurrentUser{ID: adminID, GroupKey: permission.GroupAdmin}, user.ResetPasswordInput{ID: targetID, Password: "new-password"}))
			var liveTarget, liveOther int
			require.NoError(t, pool.QueryRow(ctx, "select count(*) filter(where user_id=$1 and revoked_at is null),count(*) filter(where user_id=$2 and revoked_at is null) from session", targetID, otherID).Scan(&liveTarget, &liveOther))
			require.Zero(t, liveTarget)
			require.Equal(t, 1, liveOther)
			var untouched bool
			require.NoError(t, pool.QueryRow(ctx, "select revoked_at is null from session where id=$1", other.ID).Scan(&untouched))
			require.True(t, untouched)
		})
	}
}

func TestServiceResetPasswordRollsBackWhenSessionRevocationFails(t *testing.T) {
	ctx := context.Background()
	pool := userTestPool(t, ctx)
	insertUserGroup(t, ctx, pool, "admin", permission.AdminPermissions)
	insertUserGroup(t, ctx, pool, "user", permission.UserPermissions)
	oldHash, err := auth.HashPassword("old-password")
	require.NoError(t, err)
	targetID := insertAppUser(t, ctx, pool, "reset-target", oldHash, "Target", "user", "active", false)
	session, err := auth.NewSessionService(pool, time.Hour).Create(ctx, targetID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "create function fail_reset_session_revocation() returns trigger language plpgsql as $$ begin raise exception 'session revocation unavailable'; end $$; create trigger fail_reset_session_revocation before update of revoked_at on session for each row execute function fail_reset_session_revocation();")
	require.NoError(t, err)
	var auditBefore int
	require.NoError(t, pool.QueryRow(ctx, "select count(*) from audit_log").Scan(&auditBefore))
	service := user.NewService(pool, permission.NewService())
	err = service.ResetPassword(ctx, auth.CurrentUser{ID: "00000000-0000-0000-0000-000000000601", GroupKey: permission.GroupAdmin}, user.ResetPasswordInput{ID: targetID, Password: "new-password"})
	require.ErrorContains(t, err, "session revocation unavailable")
	var afterHash string
	var live bool
	var auditAfter int
	require.NoError(t, pool.QueryRow(ctx, "select password_hash from app_user where id=$1", targetID).Scan(&afterHash))
	require.Equal(t, oldHash, afterHash)
	require.NoError(t, pool.QueryRow(ctx, "select revoked_at is null from session where id=$1", session.ID).Scan(&live))
	require.True(t, live)
	require.NoError(t, pool.QueryRow(ctx, "select count(*) from audit_log").Scan(&auditAfter))
	require.Equal(t, auditBefore, auditAfter)
}
