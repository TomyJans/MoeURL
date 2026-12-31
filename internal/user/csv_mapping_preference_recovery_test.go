package user_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/TomyJan/MoeURL/internal/user"
	"github.com/stretchr/testify/require"
)

func receiveCSVRecovery[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(7 * time.Second):
		t.Fatal("recovery operation did not end")
		var zero T
		return zero
	}
}

func requireCSVRecoveryVersionAfter(t *testing.T, before, after *string) {
	t.Helper()
	require.NotNil(t, before)
	require.NotNil(t, after)
	oldTime, err := time.Parse(time.RFC3339Nano, *before)
	require.NoError(t, err)
	newTime, err := time.Parse(time.RFC3339Nano, *after)
	require.NoError(t, err)
	require.True(t, newTime.After(oldTime), "recovery must advance the stored instant")
}

// Recovery must invalidate an old request that has not entered the server yet.
func TestCSVMappingPreferenceRecoveryRejectsLateWrite(t *testing.T) {
	for _, name := range []string{"missing_first_clear", "saved_same_value", "cleared_same_value"} {
		t.Run(name, func(t *testing.T) {
			s, _, actor, _ := csvMappingFixture(t)
			if name != "missing_first_clear" {
				saved, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: &user.CSVMappingConfig{SchemaVersion: 1, ColumnCount: 1}})
				require.NoError(t, err)
				if name == "cleared_same_value" {
					_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: saved.Preference.UpdatedAt})
					require.NoError(t, err)
				}
			}
			before, err := s.Get(t.Context(), actor)
			require.NoError(t, err)
			arrive := make(chan struct{})
			release := sync.OnceFunc(func() { close(arrive) })
			defer release()
			late := make(chan error, 1)
			go func() {
				<-arrive
				_, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: before.Preference.UpdatedAt})
				late <- err
			}()
			recovered, err := s.Recover(t.Context(), actor)
			require.NoError(t, err)
			require.NotNil(t, recovered.Preference.UpdatedAt)
			require.NotEqual(t, before.Preference.UpdatedAt, recovered.Preference.UpdatedAt)
			if before.Preference.UpdatedAt != nil {
				requireCSVRecoveryVersionAfter(t, before.Preference.UpdatedAt, recovered.Preference.UpdatedAt)
			}
			confirmed, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: recovered.Preference.Config, ExpectedUpdatedAt: recovered.Preference.UpdatedAt})
			require.NoError(t, err)
			require.Equal(t, recovered, confirmed)
			release()
			require.ErrorIs(t, receiveCSVRecovery(t, late), user.ErrPreferencesConflict)
			after, err := s.Get(t.Context(), actor)
			require.NoError(t, err)
			require.Equal(t, recovered, after)
		})
	}
}

// A late recovery re-reads current data, so it can advance a version without restoring an old config.
func TestCSVMappingPreferenceRecoveryPreservesCurrentData(t *testing.T) {
	s, pool, actor, other := csvMappingFixture(t)
	arrive := make(chan struct{})
	release := sync.OnceFunc(func() { close(arrive) })
	defer release()
	lateResult := make(chan user.CSVMappingPreferenceResult, 1)
	lateError := make(chan error, 1)
	go func() {
		<-arrive
		result, err := s.Recover(t.Context(), actor)
		lateResult <- result
		lateError <- err
	}()
	first, err := s.Recover(t.Context(), actor)
	require.NoError(t, err)
	require.Nil(t, first.Preference.Config)
	require.NotNil(t, first.Preference.UpdatedAt)
	require.Equal(t, 1, csvAuditCount(t, pool))
	second, err := s.Recover(t.Context(), actor)
	require.NoError(t, err)
	requireCSVRecoveryVersionAfter(t, first.Preference.UpdatedAt, second.Preference.UpdatedAt)
	require.Equal(t, 2, csvAuditCount(t, pool))
	config := csvFullConfig()
	saved, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: config, ExpectedUpdatedAt: second.Preference.UpdatedAt})
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update user_group set permissions='["short_link:create","domain:use_default"]' where key='user'`)
	require.NoError(t, err)
	release()
	lateRecovery := receiveCSVRecovery(t, lateResult)
	require.NoError(t, receiveCSVRecovery(t, lateError))
	require.Equal(t, config, lateRecovery.Preference.Config)
	requireCSVRecoveryVersionAfter(t, saved.Preference.UpdatedAt, lateRecovery.Preference.UpdatedAt)
	require.Equal(t, 4, csvAuditCount(t, pool))
	_, err = pool.Exec(t.Context(), `update user_csv_mapping_preference set updated_at='2099-01-01T00:00:00.123456Z' where user_id=$1`, actor.ID)
	require.NoError(t, err)
	future, err := s.Recover(t.Context(), actor)
	require.NoError(t, err)
	require.Equal(t, "2099-01-01T00:00:00.123457Z", *future.Preference.UpdatedAt)
	require.Equal(t, config, future.Preference.Config)
	require.Equal(t, 5, csvAuditCount(t, pool))
	isolated, err := s.Get(t.Context(), other)
	require.NoError(t, err)
	require.Nil(t, isolated.Preference.UpdatedAt)
	_, err = pool.Exec(t.Context(), `update user_group set permissions='[]' where key='user'`)
	require.NoError(t, err)
	_, err = s.Recover(t.Context(), actor)
	require.ErrorIs(t, err, user.ErrPermissionDenied)
}

// Two recoveries queued on the same account each commit their own version and fixed audit.
func TestCSVMappingPreferenceRecoveryConcurrentFences(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "missing"
		if existing {
			name = "saved"
		}
		t.Run(name, func(t *testing.T) {
			s, pool, actor, _ := csvMappingFixture(t)
			var config *user.CSVMappingConfig
			initialAudits := 0
			if existing {
				config = csvFullConfig()
				_, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: config})
				require.NoError(t, err)
				initialAudits = 1
			}
			before, err := s.Get(t.Context(), actor)
			require.NoError(t, err)
			gate, err := pool.Begin(t.Context())
			require.NoError(t, err)
			defer func() { testdb.Rollback(t, gate.Rollback) }()
			_, err = gate.Exec(t.Context(), `select id from app_user where id=$1 for update`, actor.ID)
			require.NoError(t, err)
			type outcome struct {
				result user.CSVMappingPreferenceResult
				err    error
			}
			start := make(chan struct{})
			done := make(chan outcome, 2)
			for range 2 {
				go func() {
					<-start
					result, err := s.Recover(t.Context(), actor)
					done <- outcome{result, err}
				}()
			}
			close(start)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				var waiting int
				err = pool.QueryRow(ctx, `select count(*) from pg_stat_activity where datname=current_database() and pid<>pg_backend_pid() and wait_event_type='Lock' and position('LockCSVMappingPreferenceUser' in query)>0`).Scan(&waiting)
				require.NoError(t, err)
				if waiting == 2 {
					break
				}
				select {
				case <-ticker.C:
				case <-ctx.Done():
					t.Fatal("both recoveries did not reach the controlled account lock")
				}
			}
			require.NoError(t, gate.Commit(t.Context()))
			first, second := receiveCSVRecovery(t, done), receiveCSVRecovery(t, done)
			require.NoError(t, first.err)
			require.NoError(t, second.err)
			require.Equal(t, config, first.result.Preference.Config)
			require.Equal(t, config, second.result.Preference.Config)
			require.NotNil(t, first.result.Preference.UpdatedAt)
			require.NotNil(t, second.result.Preference.UpdatedAt)
			firstTime, err := time.Parse(time.RFC3339Nano, *first.result.Preference.UpdatedAt)
			require.NoError(t, err)
			secondTime, err := time.Parse(time.RFC3339Nano, *second.result.Preference.UpdatedAt)
			require.NoError(t, err)
			if secondTime.Before(firstTime) {
				first, second = second, first
			}
			requireCSVRecoveryVersionAfter(t, first.result.Preference.UpdatedAt, second.result.Preference.UpdatedAt)
			if before.Preference.UpdatedAt != nil {
				requireCSVRecoveryVersionAfter(t, before.Preference.UpdatedAt, first.result.Preference.UpdatedAt)
			}
			after, err := s.Get(t.Context(), actor)
			require.NoError(t, err)
			require.Equal(t, second.result, after)
			var audits int
			require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from audit_log where actor_id::text=$1 and resource_id=$1 and resource_type='user' and action='update' and changed_fields=array['csv_mapping_preference']`, actor.ID).Scan(&audits))
			require.Equal(t, initialAudits+2, audits)
			require.Equal(t, audits, csvAuditCount(t, pool))
		})
	}
}

// An earlier write already holding the account lock is reflected in the committed recovery snapshot.
func TestCSVMappingPreferenceRecoveryWaitsForCurrentWrite(t *testing.T) {
	s, pool, actor, _ := csvMappingFixture(t)
	gate, err := pool.Begin(t.Context())
	require.NoError(t, err)
	defer func() { testdb.Rollback(t, gate.Rollback) }()
	_, err = gate.Exec(t.Context(), `select id from app_user where id=$1 for update`, actor.ID)
	require.NoError(t, err)
	done := make(chan user.CSVMappingPreferenceResult, 1)
	errors := make(chan error, 1)
	go func() {
		result, err := s.Recover(t.Context(), actor)
		done <- result
		errors <- err
	}()
	waitForDomainPreferenceLock(t, pool, "LockCSVMappingPreferenceUser")
	_, err = gate.Exec(t.Context(), `insert into user_csv_mapping_preference(user_id,column_count,target) values($1,1,0)`, actor.ID)
	require.NoError(t, err)
	require.NoError(t, gate.Commit(t.Context()))
	result := receiveCSVRecovery(t, done)
	require.NoError(t, receiveCSVRecovery(t, errors))
	require.Equal(t, &user.CSVMappingConfig{SchemaVersion: 1, ColumnCount: 1}, result.Preference.Config)
	require.Equal(t, 1, csvAuditCount(t, pool))
}

// A canceled or rejected fence leaves the version and audit history unchanged.
func TestCSVMappingPreferenceRecoveryRollback(t *testing.T) {
	for _, failure := range []string{"audit", "audit_missing", "cancel", "timeout"} {
		t.Run(failure, func(t *testing.T) {
			s, pool, actor, _ := csvMappingFixture(t)
			saved, err := s.Get(t.Context(), actor)
			require.NoError(t, err)
			initialAudits := 0
			if failure != "audit_missing" {
				saved, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
				require.NoError(t, err)
				initialAudits = 1
			}
			if failure == "audit" || failure == "audit_missing" {
				_, err = pool.Exec(t.Context(), `create function reject_recovery_audit() returns trigger language plpgsql as $$ begin raise exception 'private recovery audit rejected';end $$;create trigger reject_recovery_audit before insert on audit_log for each row execute function reject_recovery_audit()`)
				require.NoError(t, err)
				_, err = s.Recover(t.Context(), actor)
				require.Error(t, err)
			} else {
				gate, err := pool.Begin(t.Context())
				require.NoError(t, err)
				defer func() { testdb.Rollback(t, gate.Rollback) }()
				_, err = gate.Exec(t.Context(), `select id from app_user where id=$1 for update`, actor.ID)
				require.NoError(t, err)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { _, err := s.Recover(ctx, actor); done <- err }()
				waitForDomainPreferenceLock(t, pool, "LockCSVMappingPreferenceUser")
				if failure == "cancel" {
					cancel()
				}
				select {
				case err := <-done:
					if failure == "cancel" {
						require.ErrorIs(t, err, context.Canceled)
					} else {
						require.ErrorIs(t, err, context.DeadlineExceeded)
					}
				case <-time.After(7 * time.Second):
					t.Fatal("recovery transaction did not end")
				}
				require.NoError(t, gate.Rollback(t.Context()))
			}
			after, err := s.Get(t.Context(), actor)
			require.NoError(t, err)
			require.Equal(t, saved, after)
			require.Equal(t, initialAudits, csvAuditCount(t, pool))
		})
	}
}
