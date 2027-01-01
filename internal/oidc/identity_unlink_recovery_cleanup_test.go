package oidc

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestIdentityUnlinkRecoveryCleanupDatabaseBatchAndCycleLimits(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	_, err := pool.Exec(t.Context(), `insert into oidc_unlink_recovery(operation_id,user_id,state,created_at,expires_at) select gen_random_uuid(),$1,'pending',clock_timestamp()-interval '10 minutes',clock_timestamp()-interval '5 minutes' from generate_series(1,2501)`, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `insert into oidc_unlink_recovery(operation_id,user_id,state,created_at,expires_at,completed_at) values($1,$2,'completed',clock_timestamp()-interval '26 hours',clock_timestamp()-interval '25 hours',clock_timestamp()-interval '25 hours'),($3,$2,'completed',clock_timestamp()-interval '2 hours',clock_timestamp()-interval '1 hour',clock_timestamp()-interval '1 hour'),($4,$2,'pending',clock_timestamp(),clock_timestamp()+interval '5 minutes',null)`, uuid.New(), userID, uuid.New(), uuid.New())
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	count, err := service.CleanupExpired(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 500, count)
	countRows := func(want int) {
		t.Helper()
		var count int
		require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from oidc_unlink_recovery`).Scan(&count))
		require.Equal(t, want, count)
	}
	countRows(2004)
	require.NoError(t, runOIDCUnlinkRecoveryCleanupCycle(t.Context(), service.CleanupExpired))
	countRows(4)
	require.NoError(t, runOIDCUnlinkRecoveryCleanupCycle(t.Context(), service.CleanupExpired))
	countRows(2)
	var live int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from oidc_unlink_recovery where (state='pending' and expires_at>clock_timestamp()) or (state='completed' and completed_at>clock_timestamp()-interval '24 hours')`).Scan(&live))
	require.Equal(t, 2, live)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update oidc_unlink_recovery set created_at=clock_timestamp()-interval '10 minutes',expires_at=clock_timestamp()-interval '5 minutes' where operation_id=$1`, operation.OperationID)
	require.NoError(t, err)
	count, err = service.CleanupExpired(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.ErrorIs(t, err, ErrProviderConflict)
	require.False(t, completed)
	countRows(2)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
}

func TestIdentityUnlinkRecoveryCleanupDatabaseSkipsRecordLocksWithoutOwnerLocks(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	lockedID := uuid.New()
	_, err := pool.Exec(t.Context(), `insert into oidc_unlink_recovery(operation_id,user_id,state,created_at,expires_at,completed_at) values($1,$2,'completed',clock_timestamp()-interval '26 hours',clock_timestamp()-interval '25 hours',clock_timestamp()-interval '25 hours'),($3,$2,'pending',clock_timestamp()-interval '10 minutes',clock_timestamp()-interval '5 minutes',null)`, lockedID, userID, uuid.New())
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	blocker, err := pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = blocker.Rollback(context.Background()) })
	_, err = blocker.Exec(t.Context(), `select id from app_user where id=$1 for update`, userID)
	require.NoError(t, err)
	_, err = blocker.Exec(t.Context(), `select id from session where id=$1 for update`, cookie)
	require.NoError(t, err)
	_, err = blocker.Exec(t.Context(), `select operation_id from oidc_unlink_recovery where operation_id=$1 for update`, lockedID)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	count, err := service.CleanupExpired(ctx)
	require.NoError(t, err, "cleanup must not wait for user, session or locked recovery rows")
	require.EqualValues(t, 1, count)
	var remaining uuid.UUID
	require.NoError(t, pool.QueryRow(t.Context(), `select operation_id from oidc_unlink_recovery`).Scan(&remaining))
	require.Equal(t, lockedID, remaining)
	require.NoError(t, blocker.Rollback(t.Context()))
	count, err = service.CleanupExpired(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, lockedID.String())
	require.ErrorIs(t, err, ErrProviderConflict)
	require.False(t, completed)
	var remainingCount int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from oidc_unlink_recovery`).Scan(&remainingCount))
	require.Zero(t, remainingCount)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
}
