package shortlink_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/shortlink"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func tagMergeFixture(t *testing.T, count int) (*pgxpool.Pool, *shortlink.Service, auth.CurrentUser, auth.CurrentUser, shortlink.BatchTagMergeInput) {
	t.Helper()
	pool, svc, admin, owner, tags := batchTagsFixture(t, count)
	return pool, svc, admin, owner, shortlink.BatchTagMergeInput{Items: tags.Items, FromTags: []string{"B", "legacy"}, ToTag: "C"}
}

// TestBatchTagMergePreservesData catches metadata loss, incorrect audit actors and unnecessary no-op writes.
func TestBatchTagMergePreservesData(t *testing.T) {
	for _, adminScope := range []bool{false, true} {
		for _, count := range []int{3, 100} {
			t.Run(fmt.Sprintf("admin=%t/count=%d", adminScope, count), func(t *testing.T) {
				pool, svc, admin, owner, input := tagMergeFixture(t, count)
				actor := owner
				if adminScope {
					actor = admin
				}
				_, err := pool.Exec(t.Context(), `update short_link set note='private-unchanged',tags=case when id=$1::uuid then array['B','A','C'] when id=$2::uuid then array['A','C'] else array['B','A'] end,updated_at='2099-01-01T00:00:00.123456Z'`, input.Items[0].ID, input.Items[1].ID)
				require.NoError(t, err)
				for i := range input.Items {
					input.Items[i].ExpectedUpdatedAt = "2099-01-01T00:00:00.123456Z"
				}
				var before, after string
				require.NoError(t, pool.QueryRow(t.Context(), `select jsonb_agg(to_jsonb(s)-'tags'-'updated_at' order by id)::text from short_link s`).Scan(&before))
				var result shortlink.BatchTagsResult
				if adminScope {
					result, err = svc.MergeAdminTags(t.Context(), actor, input)
				} else {
					result, err = svc.MergeOwnTags(t.Context(), actor, input)
				}
				require.NoError(t, err)
				require.Equal(t, shortlink.BatchTagsResult{ChangedCount: count - 1, UnchangedCount: 1}, result)
				for i, item := range input.Items {
					var tags []string
					var version time.Time
					require.NoError(t, pool.QueryRow(t.Context(), `select tags,updated_at from short_link where id=$1`, item.ID).Scan(&tags, &version))
					want := []string{"C", "A"}
					if i < 2 {
						want = []string{"A", "C"}
					}
					require.Equal(t, want, tags)
					if i == 1 {
						require.Equal(t, "2099-01-01T00:00:00.123456Z", version.UTC().Format(time.RFC3339Nano))
					} else {
						require.Equal(t, "2099-01-01T00:00:00.123457Z", version.UTC().Format(time.RFC3339Nano))
					}
					input.Items[i].ExpectedUpdatedAt = version.UTC().Format(time.RFC3339Nano)
				}
				require.NoError(t, pool.QueryRow(t.Context(), `select jsonb_agg(to_jsonb(s)-'tags'-'updated_at' order by id)::text from short_link s`).Scan(&after))
				require.JSONEq(t, before, after)
				var audits int
				require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from audit_log where actor_id=$1 and changed_fields=array['tags']`, actor.ID).Scan(&audits))
				require.Equal(t, count-1, audits)
				before = batchTagsSnapshot(t, pool)
				result, err = svc.MergeAdminTags(t.Context(), admin, input)
				require.NoError(t, err)
				require.Equal(t, shortlink.BatchTagsResult{UnchangedCount: count}, result)
				require.JSONEq(t, before, batchTagsSnapshot(t, pool))
			})
		}
	}
}

// TestBatchTagMergeAtomicity catches writes before validating later conflicts and audit failures.
func TestBatchTagMergeAtomicity(t *testing.T) {
	for _, kind := range []string{"stale", "noop stale", "missing", "deleted", "foreign", "audit failure"} {
		t.Run(kind, func(t *testing.T) {
			pool, svc, admin, owner, input := tagMergeFixture(t, 2)
			if input.Items[0].ID > input.Items[1].ID {
				input.Items[0], input.Items[1] = input.Items[1], input.Items[0]
			}
			want := shortlink.ErrTransferConflict
			switch kind {
			case "stale", "noop stale":
				input.Items[1].ExpectedUpdatedAt = "2026-01-01T00:00:00Z"
				if kind == "noop stale" {
					_, err := pool.Exec(t.Context(), `update short_link set tags=array['C'] where id=$1`, input.Items[1].ID)
					require.NoError(t, err)
				}
			case "missing":
				input.Items[1].ID = uuid.NewString()
				want = shortlink.ErrShortLinkMissing
			case "deleted":
				_, err := pool.Exec(t.Context(), `update short_link set deleted_at=now() where id=$1`, input.Items[1].ID)
				require.NoError(t, err)
				want = shortlink.ErrShortLinkMissing
			case "foreign":
				_, err := pool.Exec(t.Context(), `update short_link set owner_id=$2 where id=$1`, input.Items[1].ID, admin.ID)
				require.NoError(t, err)
				want = shortlink.ErrShortLinkMissing
			case "audit failure":
				_, err := pool.Exec(t.Context(), fmt.Sprintf(`alter table audit_log add constraint reject_merge_audit check(resource_id <> '%s') not valid`, input.Items[1].ID))
				require.NoError(t, err)
			}
			if kind != "audit failure" {
				_, err := pool.Exec(t.Context(), `alter table audit_log add constraint reject_early_merge check(false) not valid`)
				require.NoError(t, err)
			}
			before := batchTagsSnapshot(t, pool)
			result, err := svc.MergeOwnTags(t.Context(), owner, input)
			if kind == "audit failure" {
				require.Error(t, err)
			} else {
				require.ErrorIs(t, err, want)
			}
			require.Zero(t, result)
			require.JSONEq(t, before, batchTagsSnapshot(t, pool))
		})
	}
}

// TestBatchTagMergeDoesNotRequireReadOwn proves a write does not need the optional own-list grant.
func TestBatchTagMergeDoesNotRequireReadOwn(t *testing.T) {
	pool, svc, _, owner, input := tagMergeFixture(t, 1)
	_, err := pool.Exec(t.Context(), `update user_group set permissions=permissions-$2::text where key=$1`, owner.GroupKey, permission.ShortLinkReadOwn)
	require.NoError(t, err)
	_, err = svc.MergeOwnTags(t.Context(), owner, input)
	require.NoError(t, err)
}

// TestBatchTagMergeDatabaseFailures catches swallowed errors and partial transactions at real driver boundaries.
func TestBatchTagMergeDatabaseFailures(t *testing.T) {
	pool, _, admin, _, input := tagMergeFixture(t, 2)
	before := batchTagsSnapshot(t, pool)
	for _, prefix := range []string{"begin", "select set_config", "-- name: LockBatchTagsActor", "-- name: LockTransferActorGroup", "-- name: LockBatchTagsShortLinks", "-- name: UpdateBatchTags", "commit"} {
		t.Run(prefix, func(t *testing.T) {
			config := pool.Config()
			config.ConnConfig.Tracer = transferFaultTracer{prefix}
			faulty, err := pgxpool.NewWithConfig(t.Context(), config)
			require.NoError(t, err)
			defer faulty.Close()
			result, err := shortlink.NewService(faulty, permission.NewService()).MergeAdminTags(t.Context(), admin, input)
			require.Error(t, err)
			require.Zero(t, result)
			require.JSONEq(t, before, batchTagsSnapshot(t, pool))
		})
	}
}

// TestBatchTagMergeQueuedAuthorization observes lock waits before committing each authorization change.
func TestBatchTagMergeQueuedAuthorization(t *testing.T) {
	for _, adminScope := range []bool{false, true} {
		for _, kind := range []string{"disabled", "group", "write", "metadata", "admin"} {
			if adminScope && (kind == "write" || kind == "admin") {
				// Admin write-all and admin:access are protected grants.
				continue
			}
			if !adminScope && kind == "admin" {
				continue
			}
			t.Run(fmt.Sprintf("admin=%t/%s", adminScope, kind), func(t *testing.T) {
				pool, _, admin, owner, input := tagMergeFixture(t, 2)
				if kind == "group" {
					_, err := pool.Exec(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,'guest','Guest','[]',true,now(),now())`, uuid.NewString())
					require.NoError(t, err)
				}
				actor := owner
				if adminScope {
					actor = admin
				}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				tx, err := pool.Begin(ctx)
				require.NoError(t, err)
				defer func() { testdb.Rollback(t, tx.Rollback) }()
				query := "-- name: LockTransferActorGroup"
				switch kind {
				case "disabled":
					_, err = tx.Exec(ctx, `update app_user set status='disabled' where id=$1`, actor.ID)
					query = "-- name: LockBatchTagsActor"
				case "group":
					_, err = tx.Exec(ctx, `update app_user set group_id=(select id from user_group where key='guest') where id=$1`, actor.ID)
					query = "-- name: LockBatchTagsActor"
				default:
					capability := permission.ShortLinkSetMetadata
					if kind == "write" {
						capability = permission.ShortLinkUpdateOwn
						if adminScope {
							capability = permission.ShortLinkUpdateAll
						}
					}
					if kind == "admin" {
						capability = permission.AdminAccess
					}
					_, err = tx.Exec(ctx, `update user_group set permissions=permissions-$2::text where key=$1`, actor.GroupKey, capability)
				}
				require.NoError(t, err)
				before := batchTagsSnapshot(t, pool)
				done := make(chan error, 1)
				go func() {
					svc := shortlink.NewService(pool, permission.NewDatabaseService(pool))
					var err error
					if adminScope {
						_, err = svc.MergeAdminTags(ctx, actor, input)
					} else {
						_, err = svc.MergeOwnTags(ctx, actor, input)
					}
					done <- err
				}()
				waitBatchTagsLock(t, ctx, pool, query, done)
				require.NoError(t, tx.Commit(ctx))
				require.ErrorIs(t, <-done, shortlink.ErrPermissionDenied)
				require.JSONEq(t, before, batchTagsSnapshot(t, pool))
			})
		}
	}
}

// TestBatchTagMergeQueuedResourceChanges rejects a pending old selection after handoff or editing.
func TestBatchTagMergeQueuedResourceChanges(t *testing.T) {
	for _, kind := range []string{"transfer", "edit", "delete", "cancel", "deadline"} {
		t.Run(kind, func(t *testing.T) {
			pool, svc, admin, owner, input := tagMergeFixture(t, 2)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			tx, err := pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { testdb.Rollback(t, tx.Rollback) }()
			_, err = tx.Exec(ctx, `select id from short_link order by id for update`)
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() { _, err := svc.MergeOwnTags(ctx, owner, input); done <- err }()
			waitBatchTagsLock(t, ctx, pool, "-- name: LockBatchTagsShortLinks", done)
			if kind == "cancel" || kind == "deadline" {
				before := batchTagsSnapshot(t, pool)
				if kind == "cancel" {
					cancel()
				}
				err := <-done
				require.Error(t, err)
				if kind == "deadline" {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
				require.JSONEq(t, before, batchTagsSnapshot(t, pool))
				return
			}
			want := shortlink.ErrTransferConflict
			if kind == "transfer" {
				_, err = tx.Exec(ctx, `update short_link set owner_id=$2,updated_at=updated_at+interval '1 microsecond' where id=$1`, input.Items[1].ID, admin.ID)
				want = shortlink.ErrShortLinkMissing
			} else if kind == "delete" {
				_, err = tx.Exec(ctx, `update short_link set deleted_at=now() where id=$1`, input.Items[1].ID)
				want = shortlink.ErrShortLinkMissing
			} else {
				_, err = tx.Exec(ctx, `update short_link set tags=array['newer'],updated_at=updated_at+interval '1 microsecond' where id=$1`, input.Items[1].ID)
			}
			require.NoError(t, err)
			require.NoError(t, tx.Commit(ctx))
			before := batchTagsSnapshot(t, pool)
			require.ErrorIs(t, <-done, want)
			require.JSONEq(t, before, batchTagsSnapshot(t, pool))
		})
	}
}

// TestBatchTagMergeConcurrency catches request-order locks and a second writer silently using stale versions.
func TestBatchTagMergeConcurrency(t *testing.T) {
	for _, adminScope := range []bool{false, true} {
		for _, competing := range []string{"merge", "rename", "batch tags"} {
			t.Run(fmt.Sprintf("admin=%t/%s", adminScope, competing), func(t *testing.T) {
				pool, _, admin, owner, input := tagMergeFixture(t, 2)
				actor := owner
				if adminScope {
					actor = admin
				}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				var connections []*pgxpool.Pool
				var blocker pgx.Tx
				var workers sync.WaitGroup
				defer func() {
					cancel()
					if blocker != nil {
						testdb.Rollback(t, blocker.Rollback)
					}
					workers.Wait()
					for _, connection := range connections {
						connection.Close()
					}
				}()
				var pids [2]int32
				for i := range pids {
					config := pool.Config()
					config.MaxConns = 1
					connection, err := pgxpool.NewWithConfig(ctx, config)
					require.NoError(t, err)
					connections = append(connections, connection)
					require.NoError(t, connection.QueryRow(ctx, `select pg_backend_pid()`).Scan(&pids[i]))
				}
				// The first request is descending; PostgreSQL must still lock the lower UUID first.
				if input.Items[0].ID < input.Items[1].ID {
					input.Items[0], input.Items[1] = input.Items[1], input.Items[0]
				}
				other := input
				other.Items = []shortlink.BatchTagItem{input.Items[1], input.Items[0]}
				other.ToTag = "D"
				var err error
				blocker, err = pool.Begin(ctx)
				require.NoError(t, err)
				_, err = blocker.Exec(ctx, `select id from short_link where id=$1 for update`, input.Items[0].ID)
				require.NoError(t, err)
				type outcome struct {
					result shortlink.BatchTagsResult
					err    error
				}
				done := []chan outcome{make(chan outcome, 1), make(chan outcome, 1)}
				start := func(i int, request shortlink.BatchTagMergeInput) {
					workers.Go(func() {
						svc := shortlink.NewService(connections[i], permission.NewService())
						var result shortlink.BatchTagsResult
						var err error
						if i == 1 && competing == "rename" {
							input := shortlink.BatchTagRenameInput{Items: request.Items, FromTag: "B", ToTag: "D"}
							if adminScope {
								result, err = svc.RenameAdminTags(ctx, actor, input)
							} else {
								result, err = svc.RenameOwnTags(ctx, actor, input)
							}
						} else if i == 1 && competing == "batch tags" {
							input := shortlink.BatchTagsInput{Items: request.Items, Operation: "add", Tags: []string{"D"}}
							if adminScope {
								result, err = svc.AdminBatchTags(ctx, actor, input)
							} else {
								result, err = svc.BatchTags(ctx, actor, input)
							}
						} else if adminScope {
							result, err = svc.MergeAdminTags(ctx, actor, request)
						} else {
							result, err = svc.MergeOwnTags(ctx, actor, request)
						}
						done[i] <- outcome{result, err}
					})
				}
				waitBlockedBy := func(i int, expected int32) {
					t.Helper()
					ticker := time.NewTicker(5 * time.Millisecond)
					defer ticker.Stop()
					for {
						var blockers []int32
						var query, event string
						require.NoError(t, pool.QueryRow(ctx, `select pg_blocking_pids(pid),query,coalesce(wait_event_type,'') from pg_stat_activity where pid=$1`, pids[i]).Scan(&blockers, &query, &event))
						if strings.Contains(query, "-- name: LockBatchTagsShortLinks :many") && event == "Lock" && len(blockers) == 1 && blockers[0] == expected {
							return
						}
						select {
						case result := <-done[i]:
							t.Fatalf("writer %d completed before observed target lock: %+v", i, result)
						case <-ctx.Done():
							t.Fatalf("%v: writer %d query=%q blockers=%v expected=%d", ctx.Err(), i, query, blockers, expected)
						case <-ticker.C:
						}
					}
				}
				start(0, input)
				waitBlockedBy(0, int32(blocker.Conn().PgConn().PID()))
				start(1, other)
				waitBlockedBy(1, pids[0])
				require.NoError(t, blocker.Commit(ctx))
				winner, loser := <-done[0], <-done[1]
				require.NoError(t, winner.err)
				require.Equal(t, shortlink.BatchTagsResult{ChangedCount: 2}, winner.result)
				require.ErrorIs(t, loser.err, shortlink.ErrTransferConflict)
				require.Zero(t, loser.result)
				for _, item := range input.Items {
					var tags []string
					require.NoError(t, pool.QueryRow(ctx, `select tags from short_link where id=$1`, item.ID).Scan(&tags))
					require.Contains(t, tags, "C")
					require.NotContains(t, tags, "B")
					require.NotContains(t, tags, "D")
				}
				var audits int
				require.NoError(t, pool.QueryRow(ctx, `select count(*) from audit_log where actor_id=$1 and changed_fields=array['tags']`, actor.ID).Scan(&audits))
				require.Equal(t, 2, audits)
			})
		}
	}
}

// TestBatchTagMergeAuthorization catches bypasses of entry grants and current stored actor/group checks.
func TestBatchTagMergeAuthorization(t *testing.T) {
	for _, kind := range []string{"entry own", "entry admin", "invalid actor", "missing actor", "deleted actor", "disabled actor", "guest group", "invalid grants", "invalid input"} {
		t.Run(kind, func(t *testing.T) {
			pool, svc, admin, _, input := tagMergeFixture(t, 1)
			actor := admin
			want := shortlink.ErrPermissionDenied
			switch kind {
			case "entry own", "entry admin":
				svc = shortlink.NewService(pool, permission.NewServiceWithPermissions(nil, nil))
			case "invalid actor":
				actor.ID = "invalid"
			case "missing actor":
				actor.ID = uuid.NewString()
				svc = shortlink.NewService(pool, permission.NewService())
			case "deleted actor", "disabled actor":
				query := `update app_user set deleted_at=now() where id=$1`
				if kind == "disabled actor" {
					query = `update app_user set status='disabled' where id=$1`
				}
				_, err := pool.Exec(t.Context(), query, actor.ID)
				require.NoError(t, err)
			case "guest group":
				_, err := pool.Exec(t.Context(), `update user_group set key='guest' where key='admin'`)
				require.NoError(t, err)
			case "invalid grants":
				_, err := pool.Exec(t.Context(), `update user_group set permissions='{}' where key='admin'`)
				require.NoError(t, err)
				svc = shortlink.NewService(pool, permission.NewDatabaseService(pool))
				want = nil
			case "invalid input":
				input.FromTags = []string{input.ToTag, input.ToTag}
				want = shortlink.ErrInvalidInput
			}
			before := batchTagsSnapshot(t, pool)
			var result shortlink.BatchTagsResult
			var err error
			if kind == "entry own" {
				result, err = svc.MergeOwnTags(t.Context(), actor, input)
			} else {
				result, err = svc.MergeAdminTags(t.Context(), actor, input)
			}
			require.Error(t, err)
			if want != nil {
				require.ErrorIs(t, err, want)
			}
			require.Zero(t, result)
			require.JSONEq(t, before, batchTagsSnapshot(t, pool))
		})
	}
}

// TestBatchTagMergeLockedPermissionFailure denies an unavailable locked resolver without changing any target.
func TestBatchTagMergeLockedPermissionFailure(t *testing.T) {
	pool, _, admin, _, input := tagMergeFixture(t, 2)
	failure := errors.New("locked merge permission lookup unavailable")
	resolver := transferLockedPermissionFailure{delegate: permission.NewService(), failure: failure}
	before := batchTagsSnapshot(t, pool)
	result, err := shortlink.NewService(pool, resolver).MergeAdminTags(t.Context(), admin, input)
	require.ErrorIs(t, err, failure)
	require.Zero(t, result)
	require.JSONEq(t, before, batchTagsSnapshot(t, pool))
}

// TestBatchTagMergeStoredSources proves both source variants are merged in one write while retaining the target.
func TestBatchTagMergeStoredSources(t *testing.T) {
	for _, targetInSources := range []bool{false, true} {
		t.Run(fmt.Sprint(targetInSources), func(t *testing.T) {
			pool, svc, _, owner, input := tagMergeFixture(t, 2)
			input.FromTags = []string{"B", "legacy"}
			if targetInSources {
				input.FromTags = []string{"B", "C"}
			}
			_, err := pool.Exec(t.Context(), `update short_link set tags=case when id=$1::uuid then array['B','A','legacy','C'] else array['A','C'] end`, input.Items[0].ID)
			require.NoError(t, err)
			if targetInSources {
				_, err = pool.Exec(t.Context(), `update short_link set tags=array['B','A','C'] where id=$1`, input.Items[0].ID)
				require.NoError(t, err)
			}
			result, err := svc.MergeOwnTags(t.Context(), owner, input)
			require.NoError(t, err)
			require.Equal(t, shortlink.BatchTagsResult{ChangedCount: 1, UnchangedCount: 1}, result)
			for _, item := range input.Items {
				var tags []string
				require.NoError(t, pool.QueryRow(t.Context(), `select tags from short_link where id=$1`, item.ID).Scan(&tags))
				require.Equal(t, []string{"A", "C"}, tags)
			}
		})
	}
}

// TestBatchTagMergeSupplementalAuthority rechecks current supplemental membership after the actor lock is released.
func TestBatchTagMergeSupplementalAuthority(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(fmt.Sprint(revoke), func(t *testing.T) {
			pool, _, _, owner, input := tagMergeFixture(t, 2)
			supplemental := uuid.NewString()
			_, err := pool.Exec(t.Context(), `update user_group set permissions=permissions-'short_link:update_own'-'short_link:set_metadata' where key=$1`, owner.GroupKey)
			require.NoError(t, err)
			_, err = pool.Exec(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,$2,'Merge supplement','["short_link:update_own","short_link:set_metadata"]',false,now(),now())`, supplemental, supplemental)
			require.NoError(t, err)
			_, err = pool.Exec(t.Context(), `insert into app_user_group_membership(user_id,user_group_id) values($1,$2)`, owner.ID, supplemental)
			require.NoError(t, err)
			svc := shortlink.NewService(pool, permission.NewDatabaseService(pool))
			if !revoke {
				result, err := svc.MergeOwnTags(t.Context(), owner, input)
				require.NoError(t, err)
				require.Equal(t, 2, result.ChangedCount)
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			gate, err := pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { testdb.Rollback(t, gate.Rollback) }()
			_, err = gate.Exec(ctx, `select id from app_user where id=$1 for update`, owner.ID)
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() { _, err := svc.MergeOwnTags(ctx, owner, input); done <- err }()
			waitBatchTagsLock(t, ctx, pool, "-- name: LockBatchTagsActor", done)
			_, err = gate.Exec(ctx, `delete from app_user_group_membership where user_id=$1 and user_group_id=$2`, owner.ID, supplemental)
			require.NoError(t, err)
			require.NoError(t, gate.Commit(ctx))
			before := batchTagsSnapshot(t, pool)
			require.ErrorIs(t, <-done, shortlink.ErrPermissionDenied)
			require.JSONEq(t, before, batchTagsSnapshot(t, pool))
		})
	}
}
