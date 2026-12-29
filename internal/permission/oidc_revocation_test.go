package permission_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestOIDCProviderRevocationWaitsForProtectedAccountMutation(t *testing.T) {
	for _, change := range []string{
		`enabled=false`,
		`group_mapping='{"enabled":false,"claimName":"","mappings":[]}'::jsonb`,
		`deleted_at=clock_timestamp()`,
	} {
		t.Run(change, func(t *testing.T) {
			pool, userID, providerID := oidcRevocationFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			domainID, linkID := uuid.New(), uuid.New()
			_, err := pool.Exec(ctx, `insert into domain(id,host,display_name,purpose,enabled,is_default,created_at,updated_at) values($1,'https://revoke.example.com','Revoke','short_link',true,true,now(),now())`, domainID)
			require.NoError(t, err)
			mutation, err := pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = mutation.Rollback(context.Background()) }()
			snapshot, err := permission.NewDatabaseService(pool).ResolveAccountLockedIn(ctx, mutation, userID.String())
			require.NoError(t, err)
			require.True(t, snapshot.Has(permission.ShortLinkCreate))
			var mutationPID int
			require.NoError(t, mutation.QueryRow(ctx, `select pg_backend_pid()`).Scan(&mutationPID))

			revocation, err := pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = revocation.Rollback(context.Background()) }()
			var revokePID int
			require.NoError(t, revocation.QueryRow(ctx, `select pg_backend_pid()`).Scan(&revokePID))
			done := make(chan struct{})
			var revokeErr error
			go func() {
				_, revokeErr = revocation.Exec(ctx, `update oidc_provider set `+change+` where id=$1`, providerID)
				close(done)
			}()
			defer func() {
				cancel()
				_ = mutation.Rollback(context.Background())
				<-done
			}()

			var blocked bool
			require.Eventually(t, func() bool {
				select {
				case <-done:
					return true
				default:
				}
				err := pool.QueryRow(ctx, `select $1::int=any(pg_blocking_pids($2))`, mutationPID, revokePID).Scan(&blocked)
				return err == nil && blocked
			}, 5*time.Second, 10*time.Millisecond)
			require.True(t, blocked, "provider revocation must wait for the protected mutation's account lock")
			_, err = mutation.Exec(ctx, `insert into short_link(id,owner_id,domain_id,slug,target_url,status,created_at,updated_at) values($1,$2,$3,'protectedmutation','https://example.com/protected','active',now(),now())`, linkID, userID, domainID)
			require.NoError(t, err)
			require.NoError(t, mutation.Commit(ctx))
			<-done
			require.NoError(t, revokeErr)
			require.NoError(t, revocation.Commit(ctx))
			var persistedLinkID uuid.UUID
			require.NoError(t, pool.QueryRow(ctx, `select id from short_link where id=$1`, linkID).Scan(&persistedLinkID))
			require.Equal(t, linkID, persistedLinkID)
			snapshot, err = permission.NewDatabaseService(pool).ResolveAccount(ctx, userID.String())
			require.NoError(t, err)
			require.False(t, snapshot.Has(permission.ShortLinkCreate))
		})
	}
}

func TestLockedAccountResolutionWaitsForOIDCProviderRevocation(t *testing.T) {
	pool, userID, providerID := oidcRevocationFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	revocation, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = revocation.Rollback(context.Background()) }()
	_, err = revocation.Exec(ctx, `update oidc_provider set enabled=false where id=$1`, providerID)
	require.NoError(t, err)
	var revokePID int
	require.NoError(t, revocation.QueryRow(ctx, `select pg_backend_pid()`).Scan(&revokePID))
	reader, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = reader.Rollback(context.Background()) }()
	var readerPID int
	require.NoError(t, reader.QueryRow(ctx, `select pg_backend_pid()`).Scan(&readerPID))
	done := make(chan struct{})
	var snapshot permission.Snapshot
	var resolveErr error
	go func() {
		snapshot, resolveErr = permission.NewDatabaseService(pool).ResolveAccountLockedIn(ctx, reader, userID.String())
		close(done)
	}()
	defer func() {
		cancel()
		_ = revocation.Rollback(context.Background())
		<-done
	}()
	var blocked bool
	require.Eventually(t, func() bool {
		select {
		case <-done:
			return true
		default:
		}
		err := pool.QueryRow(ctx, `select $1::int=any(pg_blocking_pids($2))`, revokePID, readerPID).Scan(&blocked)
		return err == nil && blocked
	}, 5*time.Second, 10*time.Millisecond)
	require.True(t, blocked, "account resolution must wait for uncommitted provider revocation")
	require.NoError(t, revocation.Commit(ctx))
	<-done
	require.NoError(t, resolveErr)
	require.False(t, snapshot.Has(permission.ShortLinkCreate))
	require.NoError(t, reader.Commit(ctx))
}

func TestOIDCProviderRevocationCannotChangeCountedAccountGroups(t *testing.T) {
	pool, userID, providerID := oidcRevocationFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	reader, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = reader.Rollback(context.Background()) }()
	var readerPID int
	require.NoError(t, reader.QueryRow(ctx, `select pg_backend_pid()`).Scan(&readerPID))
	counted, resume := make(chan struct{}), make(chan struct{})
	resumeReader := sync.OnceFunc(func() { close(resume) })
	defer resumeReader()
	readDone := make(chan struct{})
	var snapshot permission.Snapshot
	var resolveErr error
	go func() {
		snapshot, resolveErr = permission.NewDatabaseService(pool).ResolveAccountLockedIn(ctx, &pausedAccountCountTx{Tx: reader, counted: counted, resume: resume}, userID.String())
		close(readDone)
	}()
	defer func() {
		cancel()
		resumeReader()
		<-readDone
	}()
	select {
	case <-counted:
	case <-ctx.Done():
		t.Fatal("permission resolver did not reach group enumeration")
	}
	revocation, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = revocation.Rollback(context.Background()) }()
	var revokePID int
	require.NoError(t, revocation.QueryRow(ctx, `select pg_backend_pid()`).Scan(&revokePID))
	revokeDone := make(chan struct{})
	var revokeErr error
	go func() {
		_, revokeErr = revocation.Exec(ctx, `update oidc_provider set enabled=false where id=$1`, providerID)
		close(revokeDone)
	}()
	defer func() {
		cancel()
		_ = reader.Rollback(context.Background())
		<-revokeDone
	}()
	var blocked bool
	require.Eventually(t, func() bool {
		select {
		case <-revokeDone:
			return true
		default:
		}
		err := pool.QueryRow(ctx, `select $1::int=any(pg_blocking_pids($2))`, readerPID, revokePID).Scan(&blocked)
		return err == nil && blocked
	}, 5*time.Second, 10*time.Millisecond)
	require.True(t, blocked, "revocation must not change memberships between the count and group-lock reads")
	resumeReader()
	<-readDone
	require.NoError(t, resolveErr, "concurrent revocation must not appear as a missing account group")
	require.True(t, snapshot.Has(permission.ShortLinkCreate))
	require.NoError(t, reader.Commit(ctx))
	<-revokeDone
	require.NoError(t, revokeErr)
	require.NoError(t, revocation.Commit(ctx))
}

func TestConcurrentOIDCProviderRevocationsLockAccountsInStableOrder(t *testing.T) {
	pool, _, providerID := oidcRevocationFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	secondProviderID := uuid.New()
	_, err := pool.Exec(ctx, `insert into oidc_provider(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at,group_mapping)
		select $2,'second','Second',issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,now(),now(),group_mapping from oidc_provider where id=$1`, providerID, secondProviderID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at)
		select $2,subject,user_id,now(),now() from external_identity where provider_id=$1 order by user_id desc`, providerID, secondProviderID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `insert into oidc_identity_group_membership(provider_id,subject,user_group_id)
		select $2,subject,user_group_id from oidc_identity_group_membership where provider_id=$1`, providerID, secondProviderID)
	require.NoError(t, err)
	var lowestID, highestID string
	require.NoError(t, pool.QueryRow(ctx, `select min(user_id::text),max(user_id::text) from external_identity where provider_id=$1`, providerID).Scan(&lowestID, &highestID))
	require.NotEqual(t, lowestID, highestID)
	blocker, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback(context.Background()) }()
	_, err = blocker.Exec(ctx, `select id from app_user where id=$1::uuid for update`, lowestID)
	require.NoError(t, err)
	var blockerPID int
	require.NoError(t, blocker.QueryRow(ctx, `select pg_backend_pid()`).Scan(&blockerPID))

	done := make(chan error, 2)
	var revocations sync.WaitGroup
	pids := make([]int, 0, 2)
	for _, id := range []uuid.UUID{providerID, secondProviderID} {
		tx, beginErr := pool.Begin(ctx)
		require.NoError(t, beginErr)
		var pid int
		require.NoError(t, tx.QueryRow(ctx, `select pg_backend_pid()`).Scan(&pid))
		pids = append(pids, pid)
		revocations.Add(1)
		go func() {
			defer revocations.Done()
			defer func() { _ = tx.Rollback(context.Background()) }()
			_, updateErr := tx.Exec(ctx, `update oidc_provider set enabled=false where id=$1`, id)
			if updateErr == nil {
				updateErr = tx.Commit(ctx)
			}
			done <- updateErr
		}()
	}
	defer func() {
		cancel()
		_ = blocker.Rollback(context.Background())
		revocations.Wait()
	}()
	require.Eventually(t, func() bool {
		var waiting int
		err := pool.QueryRow(ctx, `select count(*) from pg_stat_activity where pid=any($1::int[]) and cardinality(pg_blocking_pids(pid))>0`, pids).Scan(&waiting)
		return err == nil && waiting == 2
	}, 5*time.Second, 10*time.Millisecond)
	// A revocation waiting on the lowest account must not already hold the highest.
	probe, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = probe.Rollback(context.Background()) }()
	_, err = probe.Exec(ctx, `select id from app_user where id=$1::uuid for update nowait`, highestID)
	require.NoError(t, err)
	require.NoError(t, probe.Rollback(ctx))
	require.NoError(t, blocker.Commit(ctx))
	for range pids {
		require.NoError(t, <-done, "overlapping provider revocations must complete without a deadlock")
	}
	var count int
	require.NoError(t, pool.QueryRow(ctx, `select count(*) from oidc_identity_group_membership`).Scan(&count))
	require.Zero(t, count)
}

type pausedAccountCountTx struct {
	pgx.Tx
	counted chan struct{}
	resume  chan struct{}
}

func (tx *pausedAccountCountTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	row := tx.Tx.QueryRow(ctx, query, args...)
	if strings.Contains(query, "select count(*) from (") {
		return pausedAccountCountRow{Row: row, counted: tx.counted, resume: tx.resume}
	}
	return row
}

type pausedAccountCountRow struct {
	pgx.Row
	counted chan struct{}
	resume  chan struct{}
}

func (row pausedAccountCountRow) Scan(dest ...any) error {
	err := row.Row.Scan(dest...)
	close(row.counted)
	<-row.resume
	return err
}

func oidcRevocationFixture(t *testing.T) (*pgxpool.Pool, uuid.UUID, uuid.UUID) {
	t.Helper()
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	primaryID, groupID, userID, providerID, secondUserID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	_, err := pool.Exec(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,'user','User','[]',true,now(),now()),($2,$3,'Mapped','["short_link:create"]',false,now(),now())`, primaryID, groupID, groupID.String())
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `insert into app_user(id,username,nickname,group_id,status,builtin,created_at,updated_at) values($1,$2,'OIDC revoke',$3,'active',false,now(),now()),($4,$5,'Second OIDC account',$3,'active',false,now(),now())`, userID, "revoke-"+userID.String(), primaryID, secondUserID, "revoke-"+secondUserID.String())
	require.NoError(t, err)
	mapping := `{"enabled":true,"claimName":"groups","mappings":[{"externalValue":"engineering","groupKey":"` + groupID.String() + `"}]}`
	_, err = pool.Exec(t.Context(), `insert into oidc_provider(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at,group_mapping) values($1,'company','OIDC revoke','https://idp.example.com','client',decode('01','hex'),'https://idp.example.com/auth','https://idp.example.com/token','https://idp.example.com/jwks','["example.com"]',true,now(),now(),$2::jsonb)`, providerID, mapping)
	require.NoError(t, err)
	// Both affected accounts must participate in the provider revocation lock order.
	_, err = pool.Exec(t.Context(), `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at) values($1,'first',$2,now(),now()),($1,'second',$3,now(),now())`, providerID, userID, secondUserID)
	require.NoError(t, err)
	_, err = pool.Exec(t.Context(), `insert into oidc_identity_group_membership(provider_id,subject,user_group_id) values($1,'first',$2),($1,'second',$2)`, providerID, groupID)
	require.NoError(t, err)
	return pool, userID, providerID
}
