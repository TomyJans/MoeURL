package oidc

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/loginpolicy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func newIdentityUnlinkFixture(t *testing.T) (*identityLinkFixture, *IdentityUnlinkService) {
	t.Helper()
	f := newIdentityLinkFixture(t)
	_, err := f.pool.Exec(t.Context(), `insert into system_setting(key,value,created_at,updated_at) values('auth.local_login_enabled','true',now(),now()) on conflict(key) do update set value='true'`)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at) select id,'unlink-subject',$1,now(),now() from oidc_provider where key='company'`, f.userID)
	require.NoError(t, err)
	policy := loginpolicy.NewService(f.pool, func([]sqlc.OidcProvider) error { return nil })
	return f, NewIdentityUnlinkService(f.pool, f.service.passwords, policy)
}

func TestIdentityUnlinkDatabaseCommit(t *testing.T) {
	for _, state := range []string{"enabled", "disabled", "deleted", "corrupt runtime"} {
		t.Run(state, func(t *testing.T) {
			f, s := newIdentityUnlinkFixture(t)
			other, err := auth.NewSessionService(f.pool, time.Hour).Create(t.Context(), f.userID)
			require.NoError(t, err)
			switch state {
			case "disabled":
				_, err = f.pool.Exec(t.Context(), `update oidc_provider set enabled=false`)
			case "deleted":
				_, err = f.pool.Exec(t.Context(), `update oidc_provider set deleted_at=clock_timestamp(),enabled=false`)
			case "corrupt runtime":
				_, err = f.pool.Exec(t.Context(), `update oidc_provider set client_secret_ciphertext='broken',issuer_url='invalid'`)
			}
			require.NoError(t, err)
			require.NoError(t, s.Unlink(t.Context(), f.sessionID, f.userID, "company", " raw password "))
			require.Zero(t, f.count(t, "external_identity"))
			var revoked int
			require.NoError(t, f.pool.QueryRow(t.Context(), `select count(*) from session where user_id=$1 and revoked_at is not null and id=any($2::text[])`, f.userID, []string{f.sessionID, other.ID}).Scan(&revoked))
			require.Equal(t, 2, revoked)
			var actor, resource, action string
			var fields []string
			require.NoError(t, f.pool.QueryRow(t.Context(), `select actor_id::text,resource_id,action,changed_fields from audit_log`).Scan(&actor, &resource, &action, &fields))
			require.Equal(t, f.userID, actor)
			require.Equal(t, f.userID, resource)
			require.Equal(t, "credential_change", action)
			require.Equal(t, []string{"external_identity"}, fields)
			require.ErrorIs(t, s.Unlink(t.Context(), f.sessionID, f.userID, "company", " raw password "), auth.ErrInvalidSession)
		})
	}
}

func TestIdentityUnlinkDatabaseRejectsWithoutCredentialMutation(t *testing.T) {
	for _, tc := range []struct {
		name, sql, password, provider string
		want                          error
	}{
		{"wrong password", "", "wrong", "company", auth.ErrInvalidCredentials},
		{"local login disabled", `update system_setting set value='false' where key='auth.local_login_enabled'`, " raw password ", "company", auth.ErrLoginMethodUnavailable},
		{"missing local hash", `update app_user set password_hash=null`, " raw password ", "company", auth.ErrPasswordUnavailable},
		{"unsupported local hash", `update app_user set password_hash='unsupported'`, " raw password ", "company", auth.ErrPasswordUnavailable},
		{"unloginable username", `update app_user set username=' padded '`, " raw password ", "company", auth.ErrPasswordUnavailable},
		{"missing provider", "", " raw password ", "missing", ErrProviderNotFound},
		{"missing binding", `delete from external_identity`, " raw password ", "company", ErrIdentityLinkConflict},
		{"revoked session", `update session set revoked_at=clock_timestamp()`, " raw password ", "company", auth.ErrInvalidSession},
		{"disabled owner", `update app_user set status='disabled'`, " raw password ", "company", auth.ErrInvalidSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s := newIdentityUnlinkFixture(t)
			if tc.sql != "" {
				_, err := f.pool.Exec(t.Context(), tc.sql)
				require.NoError(t, err)
			}
			before := unlinkCredentialSnapshot(t, f.pool)
			require.ErrorIs(t, s.Unlink(t.Context(), f.sessionID, f.userID, tc.provider, tc.password), tc.want)
			require.Equal(t, before, unlinkCredentialSnapshot(t, f.pool))
		})
	}
}

func TestIdentityUnlinkDatabaseAuditFailureRollsBack(t *testing.T) {
	f, s := newIdentityUnlinkFixture(t)
	_, err := f.pool.Exec(t.Context(), `alter table audit_log add constraint reject_unlink_audit check (action <> 'credential_change')`)
	require.NoError(t, err)
	before := unlinkCredentialSnapshot(t, f.pool)
	require.Error(t, s.Unlink(t.Context(), f.sessionID, f.userID, "company", " raw password "))
	require.Equal(t, before, unlinkCredentialSnapshot(t, f.pool))
}

type unlinkPasswordProofFunc func(context.Context, string, string) (string, error)

func (f unlinkPasswordProofFunc) VerifyCurrentPassword(ctx context.Context, session, password string) (string, error) {
	return f(ctx, session, password)
}

func TestIdentityUnlinkDatabaseRechecksSessionAfterPasswordProof(t *testing.T) {
	f, s := newIdentityUnlinkFixture(t)
	s.passwords = unlinkPasswordProofFunc(func(ctx context.Context, session, password string) (string, error) {
		owner, err := f.service.passwords.VerifyCurrentPassword(ctx, session, password)
		if err != nil {
			return "", err
		}
		_, err = f.pool.Exec(ctx, `update session set revoked_at=clock_timestamp() where id=$1`, session)
		return owner, err
	})
	require.ErrorIs(t, s.Unlink(t.Context(), f.sessionID, f.userID, "company", " raw password "), auth.ErrInvalidSession)
	require.Equal(t, 1, f.count(t, "external_identity"))
	require.Zero(t, f.count(t, "audit_log"))
}

func unlinkCredentialSnapshot(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var snapshot string
	require.NoError(t, pool.QueryRow(t.Context(), `select jsonb_build_array((select jsonb_agg(to_jsonb(i) order by provider_id,subject) from external_identity i),(select jsonb_agg(to_jsonb(s) order by id) from session s),(select jsonb_agg(to_jsonb(m) order by provider_id,subject,user_group_id) from oidc_identity_group_membership m),(select jsonb_agg(to_jsonb(a) order by id) from audit_log a))::text`).Scan(&snapshot))
	return snapshot
}

func TestIdentityUnlinkDatabasePreservesOtherIdentityAndManualGroups(t *testing.T) {
	f, s := newIdentityUnlinkFixture(t)
	group := uuid.NewString()
	_, err := f.pool.Exec(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1::uuid,$1::text,'Shared group','[]',false,now(),now())`, group)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `update oidc_provider set group_mapping=jsonb_build_object('enabled',true,'claimName','groups','mappings',jsonb_build_array(jsonb_build_object('externalValue','staff','groupKey',$1::text)))`, group)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into oidc_provider(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,group_mapping,created_at,updated_at) select $1,'other','Other',issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,group_mapping,now(),now() from oidc_provider where key='company'`, uuid.NewString())
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at) select id,'other-subject',$1,now(),now() from oidc_provider where key='other'`, f.userID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into oidc_identity_group_membership(provider_id,subject,user_group_id) select provider_id,subject,$1 from external_identity`, group)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into app_user_group_membership(user_id,user_group_id) values($1,$2)`, f.userID, group)
	require.NoError(t, err)
	var before string
	require.NoError(t, f.pool.QueryRow(t.Context(), `select to_jsonb(i)::text from external_identity i join oidc_provider p on p.id=i.provider_id where p.key='other'`).Scan(&before))
	require.NoError(t, s.Unlink(t.Context(), f.sessionID, f.userID, "company", " raw password "))
	var after string
	require.NoError(t, f.pool.QueryRow(t.Context(), `select to_jsonb(i)::text from external_identity i join oidc_provider p on p.id=i.provider_id where p.key='other'`).Scan(&after))
	require.Equal(t, before, after)
	require.Equal(t, 1, f.count(t, "external_identity"))
	require.Equal(t, 1, f.count(t, "app_user_group_membership"))
	var providers []string
	require.NoError(t, f.pool.QueryRow(t.Context(), `select array_agg(p.key order by p.key) from oidc_identity_group_membership m join oidc_provider p on p.id=m.provider_id`).Scan(&providers))
	require.Equal(t, []string{"other"}, providers)
}

type unlinkPausedDatabase struct {
	*pgxpool.Pool
	entered chan uint32
	release <-chan struct{}
}

func (d *unlinkPausedDatabase) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &unlinkPausedCommit{Tx: tx, entered: d.entered, release: d.release}, nil
}

type unlinkPausedCommit struct {
	pgx.Tx
	entered chan uint32
	release <-chan struct{}
}

func (tx *unlinkPausedCommit) Commit(ctx context.Context) error {
	tx.entered <- tx.Conn().PgConn().PID()
	select {
	case <-tx.release:
		return tx.Tx.Commit(ctx)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func unlinkRuntimeProvider(t *testing.T, f *identityLinkFixture) RuntimeProvider {
	t.Helper()
	row, err := sqlc.New(f.pool).GetEnabledOIDCProviderForUpdateByKey(t.Context(), "company")
	require.NoError(t, err)
	mapping, err := decodeGroupMapping(row.GroupMapping)
	require.NoError(t, err)
	return RuntimeProvider{ID: row.ID, Key: row.Key, IssuerURL: row.IssuerUrl, ClientID: row.ClientID, UpdatedAt: row.UpdatedAt, AllowedEmailDomains: []string{"example.com"}, GroupMapping: mapping}
}

func waitUnlinkProviderLock(t *testing.T, pool *pgxpool.Pool, blocker uint32, query string, result <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		require.NoError(t, pool.QueryRow(ctx, `select exists(select 1 from pg_stat_activity where datname=current_database() and $1=any(pg_blocking_pids(pid)) and wait_event_type='Lock' and position($2 in query)=1 and position('from oidc_provider' in lower(query))>0 and position('for update' in lower(query))>0)`, blocker, "-- name: "+query+" :one").Scan(&waiting))
		if waiting {
			return
		}
		select {
		case err := <-result:
			t.Fatalf("operation returned before Provider lock release: %v", err)
		case <-ctx.Done():
			t.Fatal("operation never waited on the expected Provider query")
		case <-ticker.C:
		}
	}
}

func TestIdentityUnlinkDatabaseCommitBeforeConcurrentLogin(t *testing.T) {
	f, s := newIdentityUnlinkFixture(t)
	provider := unlinkRuntimeProvider(t, f)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	entered, release := make(chan uint32, 1), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		cancel()
		workers.Wait()
	}()
	s.database = &unlinkPausedDatabase{f.pool, entered, release}
	unlinked := make(chan error, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		unlinked <- s.Unlink(ctx, f.sessionID, f.userID, "company", " raw password ")
	}()
	var pid uint32
	select {
	case pid = <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("unlink did not reach commit")
	}
	sessions := auth.NewSessionService(f.pool, time.Hour)
	logged := make(chan error, 1)
	var fresh auth.Session
	workers.Add(1)
	go func() {
		defer workers.Done()
		var err error
		fresh, err = NewDatabaseLoginCommitter(f.pool, sessions).CommitLogin(ctx, provider, IdentityClaims{Subject: "unlink-subject", Email: "user@example.com", EmailVerified: true})
		logged <- err
	}()
	waitUnlinkProviderLock(t, f.pool, pid, "GetEnabledOIDCProviderForUpdateByKey", logged)
	close(release)
	require.NoError(t, <-unlinked)
	require.NoError(t, <-logged)
	// A first provision may create a distinct account, but cannot recover the old owner.
	require.NotEqual(t, f.userID, fresh.UserID)
	_, err := sessions.Resolve(t.Context(), f.sessionID)
	require.ErrorIs(t, err, auth.ErrInvalidSession)
	var active int
	require.NoError(t, f.pool.QueryRow(t.Context(), `select count(*) from session where user_id=$1 and revoked_at is null`, f.userID).Scan(&active))
	require.Zero(t, active)
}

func TestIdentityUnlinkDatabaseConcurrentLoginCommitIsRevoked(t *testing.T) {
	f, s := newIdentityUnlinkFixture(t)
	provider := unlinkRuntimeProvider(t, f)
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	proved, continueProof := make(chan struct{}), make(chan struct{})
	entered, release := make(chan uint32, 1), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		select {
		case <-continueProof:
		default:
			close(continueProof)
		}
		cancel()
		workers.Wait()
	}()
	s.passwords = unlinkPasswordProofFunc(func(ctx context.Context, session, password string) (string, error) {
		user, err := f.service.passwords.VerifyCurrentPassword(ctx, session, password)
		if err != nil {
			return "", err
		}
		close(proved)
		select {
		case <-continueProof:
			return user, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	unlinked := make(chan error, 1)
	workers.Add(1)
	go func() {
		defer workers.Done()
		unlinked <- s.Unlink(ctx, f.sessionID, f.userID, "company", " raw password ")
	}()
	select {
	case <-proved:
	case <-time.After(10 * time.Second):
		t.Fatal("password proof did not finish")
	}
	sessions := auth.NewSessionService(f.pool, time.Hour)
	committer := NewDatabaseLoginCommitter(f.pool, sessions)
	committer.sessions = &unlinkPausedSessionInsert{sessions, entered, release}
	logged := make(chan error, 1)
	var fresh auth.Session
	workers.Add(1)
	go func() {
		defer workers.Done()
		var err error
		fresh, err = committer.CommitLogin(ctx, provider, IdentityClaims{Subject: "unlink-subject", Email: "user@example.com", EmailVerified: true})
		logged <- err
	}()
	var pid uint32
	select {
	case pid = <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("login did not reach insertion")
	}
	close(continueProof)
	waitUnlinkProviderLock(t, f.pool, pid, "LockOIDCIdentityProviderForUnlink", unlinked)
	close(release)
	require.NoError(t, <-logged)
	require.NoError(t, <-unlinked)
	require.Equal(t, f.userID, fresh.UserID)
	for _, id := range []string{f.sessionID, fresh.ID} {
		_, err := sessions.Resolve(t.Context(), id)
		require.ErrorIs(t, err, auth.ErrInvalidSession)
	}
	require.Zero(t, f.count(t, "external_identity"))
}

type unlinkPausedSessionInsert struct {
	sessions *auth.SessionService
	entered  chan uint32
	release  <-chan struct{}
}

func (s *unlinkPausedSessionInsert) CreateIn(ctx context.Context, tx pgx.Tx, user string) (auth.Session, error) {
	s.entered <- tx.Conn().PgConn().PID()
	select {
	case <-s.release:
		return s.sessions.CreateIn(ctx, tx, user)
	case <-ctx.Done():
		return auth.Session{}, ctx.Err()
	}
}
