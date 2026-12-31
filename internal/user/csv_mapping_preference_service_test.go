package user_test

import (
	"context"
	"errors"
	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/TomyJan/MoeURL/internal/user"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"sync"
	"testing"
	"time"
)

func csvMappingFixture(t *testing.T) (*user.CSVMappingPreferenceService, *pgxpool.Pool, auth.CurrentUser, auth.CurrentUser) {
	t.Helper()
	pool := userTestPool(t, t.Context())
	insertUserGroup(t, t.Context(), pool, "user", permission.UserPermissions)
	insertUserGroup(t, t.Context(), pool, "admin", permission.AdminPermissions)
	insertUserGroup(t, t.Context(), pool, "guest", []string{})
	_, err := pool.Exec(t.Context(), `update user_group set builtin=true`)
	require.NoError(t, err)
	actor := auth.CurrentUser{ID: insertAppUser(t, t.Context(), pool, "csv-owner", "hash", "Owner", "user", "active", false), GroupKey: "user"}
	other := auth.CurrentUser{ID: insertAppUser(t, t.Context(), pool, "csv-other", "hash", "Other", "admin", "active", false), GroupKey: "admin"}
	return user.NewCSVMappingPreferenceService(pool), pool, actor, other
}
func csvFullConfig() *user.CSVMappingConfig {
	values := [7]int16{1, 2, 3, 4, 5, 6, 7}
	return &user.CSVMappingConfig{SchemaVersion: 1, ColumnCount: 8, Columns: user.CSVMappingColumns{Target: 0, Title: &values[0], Tags: &values[1], CustomSlug: &values[2], RedirectMode: &values[3], ExpiresAt: &values[4], MaxVisits: &values[5], IntermediateDelaySeconds: &values[6]}}
}
func csvAuditCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from audit_log where changed_fields=array['csv_mapping_preference']`).Scan(&n))
	return n
}

// Losing CAS, omitted tombstones, or advancing a no-op would break these externally visible revisions.
func TestCSVMappingPreferenceCASAndAudit(t *testing.T) {
	s, pool, actor, other := csvMappingFixture(t)
	unset, err := s.Get(t.Context(), actor)
	require.NoError(t, err)
	require.Nil(t, unset.Preference.Config)
	require.Nil(t, unset.Preference.UpdatedAt)
	empty, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{})
	require.NoError(t, err)
	require.Equal(t, unset, empty)
	require.Zero(t, csvAuditCount(t, pool))
	var rows int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from user_csv_mapping_preference`).Scan(&rows))
	require.Zero(t, rows)
	saved, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
	require.NoError(t, err)
	require.Equal(t, csvFullConfig(), saved.Preference.Config)
	require.NotNil(t, saved.Preference.UpdatedAt)
	require.Equal(t, 1, csvAuditCount(t, pool))
	same, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: saved.Preference.UpdatedAt})
	require.NoError(t, err)
	require.Equal(t, saved, same)
	require.Equal(t, 1, csvAuditCount(t, pool))
	_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
	require.ErrorIs(t, err, user.ErrPreferencesConflict)
	isolated, err := s.Get(t.Context(), other)
	require.NoError(t, err)
	require.Nil(t, isolated.Preference.Config)
	require.Nil(t, isolated.Preference.UpdatedAt)
	_, err = s.Update(t.Context(), other, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: saved.Preference.UpdatedAt})
	require.ErrorIs(t, err, user.ErrPreferencesConflict)
	theme := "dark"
	language := "en"
	prefs := user.NewPreferencesService(pool)
	personal, err := prefs.Update(t.Context(), actor, user.UpdatePreferencesInput{Theme: &theme, Language: &language})
	require.NoError(t, err)
	parsed, err := time.Parse(time.RFC3339Nano, *saved.Preference.UpdatedAt)
	require.NoError(t, err)
	nano := parsed.Add(time.Nanosecond).Format(time.RFC3339Nano)
	_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: &nano})
	require.ErrorIs(t, err, user.ErrPreferencesConflict)
	truncated := parsed.Truncate(time.Second).Format(time.RFC3339Nano)
	_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: &truncated})
	require.ErrorIs(t, err, user.ErrPreferencesConflict)
	// A future stored timestamp forces the SQL monotonic +1 microsecond branch.
	_, err = pool.Exec(t.Context(), `update user_csv_mapping_preference set updated_at='2099-01-01T00:00:00.123456Z' where user_id=$1`, actor.ID)
	require.NoError(t, err)
	future := "2099-01-01T00:00:00.123456Z"
	cleared, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: &future})
	require.NoError(t, err)
	require.Nil(t, cleared.Preference.Config)
	require.Equal(t, "2099-01-01T00:00:00.123457Z", *cleared.Preference.UpdatedAt)
	require.Equal(t, 2, csvAuditCount(t, pool))
	again, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: cleared.Preference.UpdatedAt})
	require.NoError(t, err)
	require.Equal(t, cleared, again)
	require.Equal(t, 2, csvAuditCount(t, pool))
	for _, old := range []*string{nil, saved.Preference.UpdatedAt, &future} {
		_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: old})
		require.ErrorIs(t, err, user.ErrPreferencesConflict)
	}
	restored, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: cleared.Preference.UpdatedAt})
	require.NoError(t, err)
	require.NotNil(t, restored.Preference.Config)
	require.Equal(t, 3, csvAuditCount(t, pool))
	_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: saved.Preference.UpdatedAt})
	require.ErrorIs(t, err, user.ErrPreferencesConflict)
	require.Equal(t, 3, csvAuditCount(t, pool))
	read, err := prefs.Get(t.Context(), actor)
	require.NoError(t, err)
	require.Equal(t, personal, read)
	var actorID, resource, resourceType, action string
	var changed []string
	require.NoError(t, pool.QueryRow(t.Context(), `select actor_id::text,resource_id,resource_type,action,changed_fields from audit_log where changed_fields=array['csv_mapping_preference'] limit 1`).Scan(&actorID, &resource, &resourceType, &action, &changed))
	require.Equal(t, actor.ID, actorID)
	require.Equal(t, actor.ID, resource)
	require.Equal(t, "user", resourceType)
	require.Equal(t, "update", action)
	require.Equal(t, []string{"csv_mapping_preference"}, changed)
}

func TestCSVMappingPreferenceConcurrentWrites(t *testing.T) {
	s, pool, actor, _ := csvMappingFixture(t)
	var expected *string
	for round := 0; round < 2; round++ {
		config := csvFullConfig()
		if round == 1 {
			config.Columns.Title = nil
		}
		start := make(chan struct{})
		results := make(chan error, 8)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				<-start
				_, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: config, ExpectedUpdatedAt: expected})
				results <- err
			})
		}
		close(start)
		wg.Wait()
		close(results)
		wins, conflicts := 0, 0
		for err := range results {
			if err == nil {
				wins++
			} else if errors.Is(err, user.ErrPreferencesConflict) {
				conflicts++
			} else {
				t.Fatal(err)
			}
		}
		require.Equal(t, 1, wins)
		require.Equal(t, 7, conflicts)
		got, err := s.Get(t.Context(), actor)
		require.NoError(t, err)
		require.Equal(t, config, got.Preference.Config)
		expected = got.Preference.UpdatedAt
	}
	current, err := s.Get(t.Context(), actor)
	require.NoError(t, err)
	beforeAudit := csvAuditCount(t, pool)
	start := make(chan struct{})
	results := make(chan user.CSVMappingPreferenceResult, 8)
	errors := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			result, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: current.Preference.Config, ExpectedUpdatedAt: current.Preference.UpdatedAt})
			results <- result
			errors <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	for result := range results {
		require.Equal(t, current, result)
	}
	require.Equal(t, beforeAudit, csvAuditCount(t, pool))
}

// Optional fields may be read after withdrawal, but cannot be saved until structural grants return.
func TestCSVMappingPreferenceLivePermissions(t *testing.T) {
	s, pool, actor, _ := csvMappingFixture(t)
	saved, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `update user_group set permissions='["short_link:create","domain:use_default"]' where key='user'`)
	require.NoError(t, err)
	read, err := s.Get(t.Context(), actor)
	require.NoError(t, err)
	require.Equal(t, saved, read)
	_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: saved.Preference.UpdatedAt})
	require.ErrorIs(t, err, user.ErrPermissionDenied)
	clear, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: saved.Preference.UpdatedAt})
	require.NoError(t, err)
	minimal := &user.CSVMappingConfig{SchemaVersion: 1, ColumnCount: 1}
	saved, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: minimal, ExpectedUpdatedAt: clear.Preference.UpdatedAt})
	require.NoError(t, err)
	supplement := uuid.NewString()
	key := uuid.NewString()
	_, err = pool.Exec(t.Context(), `with added as (insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,$2,'CSV fields','["short_link:set_metadata","short_link:custom_slug"]',false,now(),now()) returning id) insert into app_user_group_membership(user_id,user_group_id) select $3,id from added`, supplement, key, actor.ID)
	require.NoError(t, err)
	saved, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig(), ExpectedUpdatedAt: saved.Preference.UpdatedAt})
	require.NoError(t, err)
	// A custom primary group is eligible too, and the actor's stale Cookie group has no authority.
	_, err = pool.Exec(t.Context(), `with changed as (update user_group set permissions='["short_link:create","domain:use_default","short_link:set_metadata","short_link:custom_slug"]' where id=$1 returning id) update app_user set group_id=changed.id from changed where app_user.id=$2`, supplement, actor.ID)
	require.NoError(t, err)
	read, err = s.Get(t.Context(), actor)
	require.NoError(t, err)
	require.Equal(t, saved, read)
	for _, perm := range []string{"short_link:create", "domain:use_default"} {
		_, err = pool.Exec(t.Context(), `update user_group set permissions=permissions-$1::text where id=$2`, perm, supplement)
		require.NoError(t, err)
		_, err = s.Get(t.Context(), actor)
		require.ErrorIs(t, err, user.ErrPermissionDenied)
		_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: saved.Preference.UpdatedAt})
		require.ErrorIs(t, err, user.ErrPermissionDenied)
		_, err = pool.Exec(t.Context(), `update user_group set permissions=permissions||to_jsonb($1::text) where id=$2`, perm, supplement)
		require.NoError(t, err)
	}
}

func TestCSVMappingPreferenceQueuedAuthority(t *testing.T) {
	for _, change := range []string{"disabled", "deleted", "builtin", "guest", "primary", "group_permission", "supplemental_permission", "membership"} {
		for _, read := range []bool{false, true} {
			t.Run(change+map[bool]string{true: "_read", false: "_write"}[read], func(t *testing.T) {
				s, pool, actor, _ := csvMappingFixture(t)
				supplement := uuid.NewString()
				key := uuid.NewString()
				_, err := pool.Exec(t.Context(), `with added as (insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,$2,'CSV base','["short_link:create","domain:use_default"]',false,now(),now()) returning id) insert into app_user_group_membership(user_id,user_group_id) select $3,id from added`, supplement, key, actor.ID)
				require.NoError(t, err)
				if change == "group_permission" {
					_, err = pool.Exec(t.Context(), `delete from app_user_group_membership where user_id=$1`, actor.ID)
					require.NoError(t, err)
				}
				if change == "supplemental_permission" || change == "membership" {
					_, err = pool.Exec(t.Context(), `update user_group set permissions='[]' where key='user'`)
					require.NoError(t, err)
				}
				gate, err := pool.Begin(t.Context())
				require.NoError(t, err)
				defer func() { testdb.Rollback(t, gate.Rollback) }()
				statement := "CSVMappingPreferenceUser"
				if change == "group_permission" {
					_, err = gate.Exec(t.Context(), `select id from user_group where key='user' for update`)
					statement = "order by g.id for share of g"
				} else if change == "supplemental_permission" {
					_, err = gate.Exec(t.Context(), `select id from user_group where id=$1 for update`, supplement)
					statement = "order by g.id for share of g"
				} else {
					_, err = gate.Exec(t.Context(), `select id from app_user where id=$1 for update`, actor.ID)
				}
				require.NoError(t, err)
				done := make(chan error, 1)
				go func() {
					var err error
					if read {
						_, err = s.Get(t.Context(), actor)
					} else {
						_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
					}
					done <- err
				}()
				waitForDomainPreferenceLock(t, pool, statement)
				switch change {
				case "disabled":
					_, err = gate.Exec(t.Context(), `update app_user set status='disabled' where id=$1`, actor.ID)
				case "deleted":
					_, err = gate.Exec(t.Context(), `update app_user set deleted_at=clock_timestamp() where id=$1`, actor.ID)
				case "builtin":
					_, err = gate.Exec(t.Context(), `update app_user set builtin=true where id=$1`, actor.ID)
				case "guest":
					_, err = gate.Exec(t.Context(), `update app_user set group_id=(select id from user_group where key='guest') where id=$1`, actor.ID)
				case "primary":
					_, err = gate.Exec(t.Context(), `with removed as (delete from app_user_group_membership where user_id=$2) update app_user set group_id=$1 where id=$2`, supplement, actor.ID)
					if read {
						_, err = gate.Exec(t.Context(), `update user_group set permissions='[]' where id=$1`, supplement)
					}
				case "group_permission":
					_, err = gate.Exec(t.Context(), `update user_group set permissions='[]' where key='user'`)
				case "supplemental_permission":
					_, err = gate.Exec(t.Context(), `update user_group set permissions='[]' where id=$1`, supplement)
				case "membership":
					_, err = gate.Exec(t.Context(), `delete from app_user_group_membership where user_id=$1`, actor.ID)
				}
				require.NoError(t, err)
				require.NoError(t, gate.Commit(t.Context()))
				select {
				case err := <-done:
					require.ErrorIs(t, err, user.ErrPermissionDenied)
				case <-time.After(6 * time.Second):
					t.Fatal("queued operation did not finish")
				}
				require.Zero(t, csvAuditCount(t, pool))
			})
		}
	}
}

func TestCSVMappingPreferenceCancellationTimeoutAndRollback(t *testing.T) {
	for _, read := range []bool{false, true} {
		for _, lock := range []string{"account", "group", "preference"} {
			for _, cancelled := range []bool{false, true} {
				t.Run(lock+map[bool]string{true: "_read", false: "_write"}[read]+map[bool]string{true: "_cancel", false: "_timeout"}[cancelled], func(t *testing.T) {
					s, pool, actor, _ := csvMappingFixture(t)
					saved, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
					require.NoError(t, err)
					gate, err := pool.Begin(t.Context())
					require.NoError(t, err)
					defer func() { testdb.Rollback(t, gate.Rollback) }()
					statement := "CSVMappingPreferenceUser"
					switch lock {
					case "account":
						_, err = gate.Exec(t.Context(), `select id from app_user where id=$1 for update`, actor.ID)
					case "group":
						_, err = gate.Exec(t.Context(), `select id from user_group where key='user' for update`)
						statement = "order by g.id for share of g"
					case "preference":
						_, err = gate.Exec(t.Context(), `select user_id from user_csv_mapping_preference where user_id=$1 for update`, actor.ID)
						statement = "UserCSVMappingPreference"
					}
					require.NoError(t, err)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					done := make(chan error, 1)
					go func() {
						var err error
						if read {
							_, err = s.Get(ctx, actor)
						} else {
							_, err = s.Update(ctx, actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: saved.Preference.UpdatedAt})
						}
						done <- err
					}()
					waitForDomainPreferenceLock(t, pool, statement)
					if cancelled {
						cancel()
					}
					select {
					case err := <-done:
						if cancelled {
							require.ErrorIs(t, err, context.Canceled)
						} else {
							require.ErrorIs(t, err, context.DeadlineExceeded)
						}
					case <-time.After(7 * time.Second):
						t.Fatal("bounded transaction did not end")
					}
					require.NoError(t, gate.Rollback(t.Context()))
					got, err := s.Get(t.Context(), actor)
					require.NoError(t, err)
					require.Equal(t, saved, got)
					require.Equal(t, 1, csvAuditCount(t, pool))
				})
			}
		}
	}
	s, pool, actor, _ := csvMappingFixture(t)
	saved, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `create function reject_csv_audit() returns trigger language plpgsql as $$ begin if new.changed_fields=array['csv_mapping_preference'] then raise exception 'secret CSV audit rejected'; end if;return new;end $$;create trigger reject_csv_audit before insert on audit_log for each row execute function reject_csv_audit()`)
	require.NoError(t, err)
	_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: saved.Preference.UpdatedAt})
	require.Error(t, err)
	got, err := s.Get(t.Context(), actor)
	require.NoError(t, err)
	require.Equal(t, saved, got)
	require.Equal(t, 1, csvAuditCount(t, pool))
}

// Malformed callers and versions fail before touching storage, including nanosecond truncation traps.
func TestCSVMappingPreferenceInvalidInput(t *testing.T) {
	s := user.NewCSVMappingPreferenceService(nil)
	actor := auth.CurrentUser{ID: csvActorID, GroupKey: "user"}
	for _, id := range []string{"", "bad", "00000000-0000-0000-0000-000000000000", "00000000000000000000000000000391", "00000000-0000-0000-0000-000000000ABC"} {
		bad := actor
		bad.ID = id
		_, err := s.Get(t.Context(), bad)
		require.ErrorIs(t, err, user.ErrPermissionDenied)
		_, err = s.Update(t.Context(), bad, user.UpdateCSVMappingPreferenceInput{})
		require.ErrorIs(t, err, user.ErrPermissionDenied)
	}
	guest := actor
	guest.GroupKey = "guest"
	_, err := s.Get(t.Context(), guest)
	require.ErrorIs(t, err, user.ErrPermissionDenied)
	_, err = s.Update(t.Context(), guest, user.UpdateCSVMappingPreferenceInput{})
	require.ErrorIs(t, err, user.ErrPermissionDenied)
	for _, version := range []string{"bad", "0001-01-01T00:00:00Z", "2026-13-01T00:00:00Z", "2026-01-01T00:00:00.1234567891Z", "2026-01-01t00:00:00z"} {
		_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{ExpectedUpdatedAt: &version})
		require.ErrorIs(t, err, user.ErrInvalidInput)
	}
	for _, config := range []*user.CSVMappingConfig{{SchemaVersion: 2, ColumnCount: 1}, {SchemaVersion: 1, ColumnCount: 0}, {SchemaVersion: 1, ColumnCount: 9}, {SchemaVersion: 1, ColumnCount: 1, Columns: user.CSVMappingColumns{Target: -1}}} {
		_, err = s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: config})
		require.ErrorIs(t, err, user.ErrInvalidInput)
	}
}

func TestCSVMappingPreferenceFieldAuthority(t *testing.T) {
	s, pool, actor, _ := csvMappingFixture(t)
	base := `["short_link:create","domain:use_default"]`
	var expected *string
	for i := 1; i < 8; i++ {
		config := &user.CSVMappingConfig{SchemaVersion: 1, ColumnCount: 2}
		index := int16(1)
		fields := [7]**int16{&config.Columns.Title, &config.Columns.Tags, &config.Columns.CustomSlug, &config.Columns.RedirectMode, &config.Columns.ExpiresAt, &config.Columns.MaxVisits, &config.Columns.IntermediateDelaySeconds}
		*fields[i-1] = &index
		for _, grant := range []string{"short_link:custom_slug", "short_link:set_metadata"} {
			_, err := pool.Exec(t.Context(), `update user_group set permissions=$1::jsonb||to_jsonb($2::text) where key='user'`, base, grant)
			require.NoError(t, err)
			got, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: config, ExpectedUpdatedAt: expected})
			if i < 3 && grant == "short_link:set_metadata" {
				require.NoError(t, err)
				expected = got.Preference.UpdatedAt
			} else {
				require.ErrorIs(t, err, user.ErrPermissionDenied)
			}
		}
		_, err := pool.Exec(t.Context(), `update user_group set permissions=$1::jsonb||'["short_link:custom_slug","short_link:set_metadata"]'::jsonb where key='user'`, base)
		require.NoError(t, err)
		got, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: config, ExpectedUpdatedAt: expected})
		require.NoError(t, err)
		expected = got.Preference.UpdatedAt
	}
}

// Real query, trigger, and deferred-commit failures leave neither a preset nor its audit committed.
func TestCSVMappingPreferenceStorageFailures(t *testing.T) {
	for _, failure := range []string{"begin", "missing_account", "account_query", "resolver", "preset_query", "save", "save_no_row", "audit", "commit"} {
		t.Run(failure, func(t *testing.T) {
			s, pool, actor, _ := csvMappingFixture(t)
			var err error
			switch failure {
			case "begin":
				pool.Close()
			case "missing_account":
				_, err = pool.Exec(t.Context(), `delete from app_user where id=$1`, actor.ID)
			case "account_query":
				_, err = pool.Exec(t.Context(), `alter table app_user rename to private_csv_account`)
			case "resolver":
				_, err = pool.Exec(t.Context(), `update user_group set permissions='["invalid:permission"]' where key='user'`)
			case "preset_query":
				_, err = pool.Exec(t.Context(), `alter table user_csv_mapping_preference rename to private_csv_preset`)
			case "save":
				_, err = pool.Exec(t.Context(), `create function reject_csv_save() returns trigger language plpgsql as $$ begin raise exception 'private CSV save rejected';end $$;create trigger reject_csv_save before insert on user_csv_mapping_preference for each row execute function reject_csv_save()`)
			case "save_no_row":
				_, err = pool.Exec(t.Context(), `create function reject_csv_save() returns trigger language plpgsql as $$ begin return null;end $$;create trigger reject_csv_save before insert on user_csv_mapping_preference for each row execute function reject_csv_save()`)
			case "audit":
				_, err = pool.Exec(t.Context(), `create function reject_csv_audit() returns trigger language plpgsql as $$ begin raise exception 'private CSV audit rejected';end $$;create trigger reject_csv_audit before insert on audit_log for each row execute function reject_csv_audit()`)
			case "commit":
				_, err = pool.Exec(t.Context(), `create function reject_csv_commit() returns trigger language plpgsql as $$ begin raise exception 'private CSV commit rejected';end $$;create constraint trigger reject_csv_commit after insert on user_csv_mapping_preference deferrable initially deferred for each row execute function reject_csv_commit()`)
			}
			require.NoError(t, err)
			got, err := s.Update(t.Context(), actor, user.UpdateCSVMappingPreferenceInput{Config: csvFullConfig()})
			require.Error(t, err)
			require.Nil(t, got.Preference.Config)
			require.Nil(t, got.Preference.UpdatedAt)
			if failure == "missing_account" {
				require.ErrorIs(t, err, user.ErrPermissionDenied)
			}
			if failure == "save_no_row" {
				require.ErrorIs(t, err, user.ErrPreferencesConflict)
			}
			switch failure {
			case "begin", "missing_account", "account_query", "resolver", "preset_query":
				_, err = s.Get(t.Context(), actor)
				require.Error(t, err)
			default:
				read, err := s.Get(t.Context(), actor)
				require.NoError(t, err)
				require.Nil(t, read.Preference.Config)
				require.Nil(t, read.Preference.UpdatedAt)
				require.Zero(t, csvAuditCount(t, pool))
			}
		})
	}
}
