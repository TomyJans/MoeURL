package oidc

import (
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestIdentityUnlinkRecoveryPrepareExecuteRED(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	var groupID uuid.UUID
	require.NoError(t, pool.QueryRow(t.Context(), `select id from user_group where key='user'`).Scan(&groupID))
	userID := uuid.New()
	_, err := pool.Exec(t.Context(), `insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) values($1,$2,'Recovery User',null,$3,'active',false,clock_timestamp(),clock_timestamp())`, userID, "recovery-"+userID.String(), groupID)
	require.NoError(t, err)
	session, err := auth.NewSessionService(pool, time.Hour).Create(t.Context(), userID.String())
	require.NoError(t, err)

	service := NewIdentityUnlinkRecoveryService(pool)
	operation, err := service.PrepareRecovery(t.Context(), session.ID, userID.String())
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, operation.OperationID)
	require.True(t, operation.ExpiresAt.After(time.Now()))

	completed, err := service.ExecuteRecovery(t.Context(), session.ID, userID.String(), operation.OperationID.String())
	require.NoError(t, err)
	require.True(t, completed)

	var revoked bool
	require.NoError(t, pool.QueryRow(t.Context(), `select revoked_at is not null from session where id=$1`, session.ID).Scan(&revoked))
	require.True(t, revoked)
}

func recoveryFixture(t *testing.T) (*pgxpool.Pool, *IdentityUnlinkRecoveryService, string, string) {
	t.Helper()
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	var groupID uuid.UUID
	require.NoError(t, pool.QueryRow(t.Context(), `select id from user_group where key='user'`).Scan(&groupID))
	userID := uuid.New()
	_, err := pool.Exec(t.Context(), `insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) values($1,$2,'Recovery User',null,$3,'active',false,clock_timestamp(),clock_timestamp())`, userID, "recovery-"+userID.String(), groupID)
	require.NoError(t, err)
	session, err := auth.NewSessionService(pool, time.Hour).Create(t.Context(), userID.String())
	require.NoError(t, err)
	return pool, NewIdentityUnlinkRecoveryService(pool), userID.String(), session.ID
}

func TestIdentityUnlinkRecoveryExpiredCookieOnlyReadsCompletedReceipt(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update session set expires_at=clock_timestamp()-interval '1 second' where id=$1`, cookie)
	require.NoError(t, err)
	_, err = service.PrepareRecovery(t.Context(), cookie, userID)
	require.ErrorIs(t, err, auth.ErrInvalidSession)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.NoError(t, err)
	require.True(t, completed)
	before := sessionSnapshotForRecovery(t, pool, userID)
	completed, err = service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.NoError(t, err)
	require.True(t, completed)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
}

func TestIdentityUnlinkRecoveryRejectsBuiltinOwner(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update app_user set builtin=true where id=$1`, userID)
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.ErrorIs(t, err, auth.ErrInvalidSession)
	require.False(t, completed)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
}

func TestIdentityUnlinkRecoveryRejectsGuestOwner(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	var guestGroup uuid.UUID
	require.NoError(t, pool.QueryRow(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,'guest','Guest','[]',true,clock_timestamp(),clock_timestamp()) returning id`, uuid.New()).Scan(&guestGroup))
	_, err = pool.Exec(t.Context(), `update app_user set group_id=$2 where id=$1`, userID, guestGroup)
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.ErrorIs(t, err, auth.ErrInvalidSession)
	require.False(t, completed)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
}

func TestIdentityUnlinkRecoveryRevokedCookieRequiresPreRevocationPending(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update session set revoked_at=clock_timestamp()+interval '1 second' where id=$1`, cookie)
	require.NoError(t, err)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.NoError(t, err)
	require.True(t, completed)
}

func TestIdentityUnlinkRecoveryRevokedCookieRejectsLaterPending(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update session set revoked_at=(select created_at-interval '1 microsecond' from oidc_unlink_recovery where operation_id=$2) where id=$1`, cookie, operation.OperationID)
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.ErrorIs(t, err, ErrProviderConflict)
	require.False(t, completed)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
	var state string
	require.NoError(t, pool.QueryRow(t.Context(), `select state from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&state))
	require.Equal(t, "pending", state)
}

func TestIdentityUnlinkRecoveryRevokedCookieEqualPendingTimeAllowed(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update session set revoked_at=(select created_at from oidc_unlink_recovery where operation_id=$2) where id=$1`, cookie, operation.OperationID)
	require.NoError(t, err)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.NoError(t, err)
	require.True(t, completed)
}

func TestIdentityUnlinkRecoveryOwnerScoped(t *testing.T) {
	poolA, serviceA, userA, cookieA := recoveryFixture(t)
	operation, err := serviceA.PrepareRecovery(t.Context(), cookieA, userA)
	require.NoError(t, err)
	var groupID uuid.UUID
	require.NoError(t, poolA.QueryRow(t.Context(), `select id from user_group where key='user'`).Scan(&groupID))
	userBID := uuid.New()
	_, err = poolA.Exec(t.Context(), `insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) values($1,$2,'Recovery User B',null,$3,'active',false,clock_timestamp(),clock_timestamp())`, userBID, "recovery-"+userBID.String(), groupID)
	require.NoError(t, err)
	cookieB, err := auth.NewSessionService(poolA, time.Hour).Create(t.Context(), userBID.String())
	require.NoError(t, err)
	completed, err := serviceA.ExecuteRecovery(t.Context(), cookieB.ID, userBID.String(), operation.OperationID.String())
	require.ErrorIs(t, err, ErrProviderConflict)
	require.False(t, completed)
	var state string
	require.NoError(t, poolA.QueryRow(t.Context(), `select state from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&state))
	require.Equal(t, "pending", state)
}

func TestIdentityUnlinkRecoveryMigrationDownPreservesReceipts(t *testing.T) {
	pool, _, userID, _ := recoveryFixture(t)
	_, err := pool.Exec(t.Context(), `insert into oidc_unlink_recovery(operation_id,user_id,state,created_at,expires_at) values($1,$2,'pending',clock_timestamp(),clock_timestamp()+interval '5 minutes')`, uuid.New(), userID)
	require.NoError(t, err)
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	database, err := sql.Open("pgx", pool.Config().ConnString())
	require.NoError(t, err)
	defer database.Close()
	require.NoError(t, goose.SetDialect("postgres"))
	err = goose.DownTo(database, filepath.Join(filepath.Dir(source), "..", "..", "migrations"), 54)
	require.ErrorContains(t, err, "cannot drop oidc_unlink_recovery with recovery records")
	var records int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from oidc_unlink_recovery`).Scan(&records))
	require.Equal(t, 1, records)
}

func TestIdentityUnlinkRecoveryExpiredPendingRejectsWithoutRevocation(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update oidc_unlink_recovery set created_at=clock_timestamp()-interval '10 minutes', expires_at=clock_timestamp()-interval '5 minutes' where operation_id=$1`, operation.OperationID)
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.ErrorIs(t, err, ErrProviderConflict)
	require.False(t, completed)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
}

func TestIdentityUnlinkRecoveryExecuteAfterOwnerGroupChange(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)

	guestGroup := uuid.New()
	_, err = pool.Exec(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,'guest','Guest','[]',true,clock_timestamp(),clock_timestamp())`, guestGroup)
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	blocker, err := pool.Acquire(t.Context())
	require.NoError(t, err)
	defer blocker.Release()
	_, err = blocker.Exec(t.Context(), `begin`)
	require.NoError(t, err)
	_, err = blocker.Exec(t.Context(), `select id from app_user where id=$1 for update`, userID)
	require.NoError(t, err)

	type result struct {
		completed bool
		err       error
	}
	done := make(chan result, 1)
	go func() {
		completed, runErr := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
		done <- result{completed, runErr}
	}()
	deadline := time.Now().Add(5 * time.Second)
	blocked := false
	for time.Now().Before(deadline) && !blocked {
		var pid int32
		err = pool.QueryRow(t.Context(), `select pid from pg_stat_activity where datname=current_database() and wait_event_type=$1 and query like $2 and $3=any(pg_blocking_pids(pid)) order by query_start desc limit 1`, "Lock", "%select id from app_user where id =%for update%", int32(blocker.Conn().PgConn().PID())).Scan(&pid)
		if err == nil {
			require.NoError(t, pool.QueryRow(t.Context(), `select cardinality(pg_blocking_pids($1))>0`, pid).Scan(&blocked))
		}
		if !blocked {
			time.Sleep(10 * time.Millisecond)
		}
	}
	require.True(t, blocked, "execute did not wait on the owner row lock")
	_, err = blocker.Exec(t.Context(), `update app_user set group_id=$2, updated_at=clock_timestamp() where id=$1`, userID, guestGroup)
	require.NoError(t, err)
	_, err = blocker.Exec(t.Context(), `commit`)
	require.NoError(t, err)

	got := <-done
	require.ErrorIs(t, got.err, auth.ErrInvalidSession)
	require.False(t, got.completed)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
	var state string
	require.NoError(t, pool.QueryRow(t.Context(), `select state from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&state))
	require.Equal(t, "pending", state)
}

func sessionSnapshotForRecovery(t *testing.T, pool *pgxpool.Pool, userID string) string {
	t.Helper()
	var snapshot string
	require.NoError(t, pool.QueryRow(t.Context(), `select coalesce(jsonb_agg(jsonb_build_array(id,revoked_at,expires_at) order by id),'[]'::jsonb)::text from session where user_id=$1`, userID).Scan(&snapshot))
	return snapshot
}

func TestIdentityUnlinkRecoverySessionLockWaitPastExpiryDoesNotRevoke(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update oidc_unlink_recovery set created_at=clock_timestamp()-interval '5 minutes', expires_at=clock_timestamp()+interval '2 seconds' where operation_id=$1`, operation.OperationID)
	require.NoError(t, err)
	blocker, err := pool.Acquire(t.Context())
	require.NoError(t, err)
	defer blocker.Release()
	_, err = blocker.Exec(t.Context(), `begin`)
	require.NoError(t, err)
	_, err = blocker.Exec(t.Context(), `select id from session where id=$1 for update`, cookie)
	require.NoError(t, err)
	type executionResult struct {
		completed bool
		err       error
	}
	done := make(chan executionResult, 1)
	go func() {
		completed, runErr := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
		done <- executionResult{completed, runErr}
	}()
	deadline := time.Now().Add(5 * time.Second)
	blocked := false
	for time.Now().Before(deadline) && !blocked {
		var pid int32
		err = pool.QueryRow(t.Context(), `select pid from pg_stat_activity where datname=current_database() and wait_event_type='Lock' and query like '%select id, revoked_at, expires_at from session%' and $1=any(pg_blocking_pids(pid)) order by query_start desc limit 1`, int32(blocker.Conn().PgConn().PID())).Scan(&pid)
		if err == nil {
			require.NoError(t, pool.QueryRow(t.Context(), `select cardinality(pg_blocking_pids($1))>0`, pid).Scan(&blocked))
		}
		if !blocked {
			time.Sleep(10 * time.Millisecond)
		}
	}
	require.True(t, blocked, "execute did not wait on cookie lock")
	var expiredAtBlock bool
	require.NoError(t, pool.QueryRow(t.Context(), `select clock_timestamp()>=expires_at from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&expiredAtBlock))
	require.False(t, expiredAtBlock, "cookie lock wait was first observed after operation expiry")
	for {
		var expired bool
		require.NoError(t, pool.QueryRow(t.Context(), `select clock_timestamp()>=expires_at from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&expired))
		if expired {
			break
		}
		require.Less(t, time.Now(), deadline)
		time.Sleep(10 * time.Millisecond)
	}
	_, err = blocker.Exec(t.Context(), `rollback`)
	require.NoError(t, err)
	got := <-done
	require.ErrorIs(t, got.err, ErrProviderConflict)
	require.False(t, got.completed)
	var revoked int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from session where user_id=$1 and revoked_at is not null`, userID).Scan(&revoked))
	require.Zero(t, revoked)
}

func TestIdentityUnlinkRecoveryNonCookieSessionLockWaitPastExpiryDoesNotRevoke(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	otherSession, err := auth.NewSessionService(pool, time.Hour).Create(t.Context(), userID)
	require.NoError(t, err)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	_, err = pool.Exec(t.Context(), `update oidc_unlink_recovery set created_at=clock_timestamp()-interval '5 minutes',expires_at=clock_timestamp()+interval '2 seconds' where operation_id=$1`, operation.OperationID)
	require.NoError(t, err)
	blocker, err := pool.Acquire(t.Context())
	require.NoError(t, err)
	defer blocker.Release()
	_, err = blocker.Exec(t.Context(), `begin`)
	require.NoError(t, err)
	_, err = blocker.Exec(t.Context(), `select id from session where id=$1 for update`, otherSession.ID)
	require.NoError(t, err)
	type executionResult struct {
		completed bool
		err       error
	}
	done := make(chan executionResult, 1)
	go func() {
		completed, runErr := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
		done <- executionResult{completed, runErr}
	}()
	deadline := time.Now().Add(5 * time.Second)
	blocked := false
	for time.Now().Before(deadline) && !blocked {
		var pid int32
		err = pool.QueryRow(t.Context(), `select pid from pg_stat_activity where datname=current_database() and wait_event_type='Lock' and query like '%select id from session where user_id%' and $1=any(pg_blocking_pids(pid)) order by query_start desc limit 1`, int32(blocker.Conn().PgConn().PID())).Scan(&pid)
		if err == nil {
			require.NoError(t, pool.QueryRow(t.Context(), `select cardinality(pg_blocking_pids($1))>0`, pid).Scan(&blocked))
		}
		if !blocked {
			time.Sleep(10 * time.Millisecond)
		}
	}
	require.True(t, blocked, "execute did not wait on the non-cookie owner session")
	var expiredAtBlock bool
	require.NoError(t, pool.QueryRow(t.Context(), `select clock_timestamp() >= expires_at from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&expiredAtBlock))
	require.False(t, expiredAtBlock, "non-cookie session lock was first observed after operation expiry")
	for {
		var expired bool
		require.NoError(t, pool.QueryRow(t.Context(), `select clock_timestamp()>=expires_at from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&expired))
		if expired {
			break
		}
		require.Less(t, time.Now(), deadline)
		time.Sleep(10 * time.Millisecond)
	}
	_, err = blocker.Exec(t.Context(), `rollback`)
	require.NoError(t, err)
	got := <-done
	require.ErrorIs(t, got.err, ErrProviderConflict)
	require.False(t, got.completed)
	var state string
	require.NoError(t, pool.QueryRow(t.Context(), `select state from oidc_unlink_recovery where operation_id=$1`, operation.OperationID).Scan(&state))
	require.Equal(t, "pending", state)
	var snapshot string
	require.NoError(t, pool.QueryRow(t.Context(), `select coalesce(jsonb_agg(jsonb_build_array(id,revoked_at,expires_at) order by id),'[]'::jsonb)::text from session where user_id=$1`, userID).Scan(&snapshot))
	require.Equal(t, before, snapshot)
}

func TestIdentityUnlinkRecoveryLateReceiptPreservesNewSession(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	completed, err := service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.NoError(t, err)
	require.True(t, completed)
	newSession, err := auth.NewSessionService(pool, time.Hour).Create(t.Context(), userID)
	require.NoError(t, err)
	before := sessionSnapshotForRecovery(t, pool, userID)
	completed, err = service.ExecuteRecovery(t.Context(), cookie, userID, operation.OperationID.String())
	require.NoError(t, err)
	require.True(t, completed)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
	var revoked bool
	require.NoError(t, pool.QueryRow(t.Context(), `select revoked_at is not null from session where id=$1`, newSession.ID).Scan(&revoked))
	require.False(t, revoked)
}

func TestIdentityUnlinkRecoveryCapacityRetainsLiveRecords(t *testing.T) {
	pool, service, userID, cookie := recoveryFixture(t)
	for i := 0; i < 32; i++ {
		_, err := pool.Exec(t.Context(), `insert into oidc_unlink_recovery(operation_id,user_id,state,created_at,expires_at,completed_at) values($1,$2,'completed',clock_timestamp()-interval '25 hours',clock_timestamp()-interval '24 hours',clock_timestamp()-interval '25 hours')`, uuid.New(), userID)
		require.NoError(t, err)
	}
	for i := 0; i < 32; i++ {
		_, err := pool.Exec(t.Context(), `insert into oidc_unlink_recovery(operation_id,user_id,state,created_at,expires_at) values($1,$2,'pending',clock_timestamp()-interval '10 minutes',clock_timestamp()-interval '5 minutes')`, uuid.New(), userID)
		require.NoError(t, err)
	}
	operation, err := service.PrepareRecovery(t.Context(), cookie, userID)
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, operation.OperationID)
	for i := 0; i < 31; i++ {
		_, err := pool.Exec(t.Context(), `insert into oidc_unlink_recovery(operation_id,user_id,state,created_at,expires_at) values($1,$2,'pending',clock_timestamp(),clock_timestamp()+interval '5 minutes')`, uuid.New(), userID)
		require.NoError(t, err)
	}
	before := sessionSnapshotForRecovery(t, pool, userID)
	_, err = service.PrepareRecovery(t.Context(), cookie, userID)
	require.ErrorIs(t, err, auth.ErrLoginRateLimited)
	require.Equal(t, before, sessionSnapshotForRecovery(t, pool, userID))
	var live int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from oidc_unlink_recovery where user_id=$1`, userID).Scan(&live))
	require.Equal(t, 32, live)
}

func TestIdentityUnlinkRecoveryCleanupCycleUsesMaximumFourBatches(t *testing.T) {
	calls := 0
	err := runOIDCUnlinkRecoveryCleanupCycle(t.Context(), func(context.Context) (int64, error) { calls++; return 500, nil })
	require.NoError(t, err)
	require.Equal(t, 4, calls)
}
