package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These PostgreSQL tests are prepared for R1. The local budget blocks execution.
// The unlink helper implements only the frozen identity/session transaction contract.
func TestOIDCLoginUnlinkAfterResolutionBeforeSession(t *testing.T) {
	pool, session := r1LegacyWindowSession(t)
	// This is a historical vulnerability witness, not proof of the new CommitLogin path.
	if _, err := auth.NewSessionService(pool, time.Hour).Resolve(t.Context(), session.ID); err != nil {
		t.Fatalf("old window did not reproduce: %v", err)
	}
}

func r1LegacyWindowSession(t *testing.T) (*pgxpool.Pool, auth.Session) {
	t.Helper()
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	claims := IdentityClaims{Subject: "legacy-window", Email: "user@example.com", EmailVerified: true}
	resolver := NewDatabaseIdentityResolver(pool)
	user, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatal(err)
	}
	resolved, release := make(chan struct{}), make(chan struct{})
	type outcome struct {
		session auth.Session
		err     error
	}
	result := make(chan outcome, 1)
	go func() {
		// Reproduce the old production sequence exactly, with the gap controlled by channels.
		oldUser, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
		if err != nil {
			result <- outcome{err: err}
			return
		}
		close(resolved)
		<-release
		session, err := auth.NewSessionService(pool, time.Hour).Create(t.Context(), oldUser.ID)
		result <- outcome{session, err}
	}()
	select {
	case <-resolved:
	case <-time.After(10 * time.Second):
		t.Fatal("old resolver did not return")
	}
	simulateR1Unlink(t, pool, provider, claims.Subject, user.ID)
	close(release)
	old := <-result
	if old.err != nil {
		t.Fatal(old.err)
	}
	return pool, old.session
}

func TestOIDCLoginSessionCommitBeforeUnlinkIsRevoked(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	sessions := auth.NewSessionService(pool, time.Hour)
	entered, release := make(chan struct{}), make(chan struct{})
	committer := NewDatabaseLoginCommitter(pool, sessions)
	committer.sessions = &r1PausedSessionInsert{sessions: sessions, entered: entered, release: release}
	claims := IdentityClaims{Subject: "atomic-window", Email: "user@example.com", EmailVerified: true}
	type outcome struct {
		session auth.Session
		err     error
	}
	result := make(chan outcome, 1)
	go func() {
		session, err := committer.CommitLogin(t.Context(), provider, claims)
		result <- outcome{session, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("login did not reach in-transaction insertion")
	}
	// The session write and all preceding identity writes are still uncommitted.
	var visible int
	if err := pool.QueryRow(t.Context(), "select count(*) from external_identity where provider_id=$1 and subject=$2", provider.ID, claims.Subject).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("uncommitted identity visible=%d err=%v", visible, err)
	}
	close(release)
	login := <-result
	if login.err != nil {
		t.Fatal(login.err)
	}
	simulateR1Unlink(t, pool, provider, claims.Subject, login.session.UserID)
	if _, err := sessions.Resolve(t.Context(), login.session.ID); !errors.Is(err, auth.ErrInvalidSession) {
		t.Fatalf("late login cookie remained valid: %v", err)
	}
	// The deterministic original username remains reserved, so a fresh removed identity
	// cannot regain that original account through the first-provision path.
	if _, err := NewDatabaseLoginCommitter(pool, sessions).CommitLogin(t.Context(), provider, claims); err == nil {
		t.Fatal("removed identity regained original deterministic username")
	}
}

func TestOIDCLoginSessionInsertFailureRollsBackProvisioning(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	groupID, groupKey := uuid.New(), uuid.NewString()
	if _, err := pool.Exec(t.Context(), "insert into user_group (id,key,name,permissions,builtin,created_at,updated_at) values ($1,$2,'R1 mapped','[]',false,now(),now())", groupID, groupKey); err != nil {
		t.Fatal(err)
	}
	provider.GroupMapping = GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: "staff", GroupKey: groupKey}}}
	mapping, err := json.Marshal(provider.GroupMapping)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), "update oidc_provider set group_mapping=$2 where id=$1 returning updated_at", provider.ID, mapping).Scan(&provider.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionService(pool, time.Hour)
	committer := NewDatabaseLoginCommitter(pool, sessions)
	failure := &r1FailedSessionInsert{provider: provider, subject: "rollback", groupID: groupID}
	committer.sessions = failure
	session, err := committer.CommitLogin(t.Context(), provider, IdentityClaims{Subject: "rollback", Email: "user@example.com", EmailVerified: true, Groups: []string{"staff"}})
	var pgError *pgconn.PgError
	if failure.calls != 1 || session != (auth.Session{}) || !errors.As(err, &pgError) || pgError.Code != "23503" {
		t.Fatalf("injected FK failure: calls=%d session=%#v err=%v", failure.calls, session, err)
	}
	for _, table := range []string{"app_user", "external_identity", "oidc_identity_group_membership", "session"} {
		var count int
		if err := pool.QueryRow(t.Context(), "select count(*) from "+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s count=%d err=%v", table, count, err)
		}
	}
}

type r1PausedSessionInsert struct {
	sessions *auth.SessionService
	entered  chan struct{}
	release  chan struct{}
}

func (s *r1PausedSessionInsert) CreateIn(ctx context.Context, tx pgx.Tx, user string) (auth.Session, error) {
	close(s.entered)
	select {
	case <-s.release:
	case <-ctx.Done():
		return auth.Session{}, ctx.Err()
	}
	return s.sessions.CreateIn(ctx, tx, user)
}

type r1FailedSessionInsert struct {
	calls    int
	provider RuntimeProvider
	subject  string
	groupID  uuid.UUID
}

func (s *r1FailedSessionInsert) CreateIn(ctx context.Context, tx pgx.Tx, user string) (auth.Session, error) {
	s.calls++
	var ready bool
	err := tx.QueryRow(ctx, `select exists(select 1 from app_user where id=$1)
		and exists(select 1 from external_identity where provider_id=$2 and subject=$3 and user_id=$1)
		and exists(select 1 from oidc_identity_group_membership where provider_id=$2 and subject=$3 and user_group_id=$4)`, user, s.provider.ID, s.subject, s.groupID).Scan(&ready)
	if err != nil {
		return auth.Session{}, err
	}
	if !ready {
		return auth.Session{}, errors.New("resolver writes missing before session FK injection")
	}
	// A real FK violation aborts the PostgreSQL transaction after all resolver writes.
	return auth.NewSessionService(nil, time.Hour).CreateIn(ctx, tx, uuid.NewString())
}

func simulateR1Unlink(t *testing.T, pool *pgxpool.Pool, provider RuntimeProvider, subject, owner string) {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	queries := sqlc.New(tx)
	if _, err := queries.GetEnabledOIDCProviderForUpdateByKey(t.Context(), provider.Key); err != nil {
		t.Fatal(err)
	}
	if err := queries.LockExternalIdentityKey(t.Context(), uuidString(provider.ID)+":"+subject); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "select id from app_user where id=$1 for update", owner); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "delete from external_identity where provider_id=$1 and subject=$2 and user_id=$3", provider.ID, subject, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "update session set revoked_at=clock_timestamp() where user_id=$1 and revoked_at is null", owner); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// TestOIDCLoginUnlinkCommitsBeforeLogin waits for the login to block on the
// Provider row held by unlink, then commits unlink before allowing resolution.
func TestOIDCLoginUnlinkCommitsBeforeLogin(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	claims := IdentityClaims{Subject: "unlink-first", Email: "user@example.com", EmailVerified: true}
	owner, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	queries := sqlc.New(tx)
	if _, err := queries.GetEnabledOIDCProviderForUpdateByKey(t.Context(), provider.Key); err != nil {
		t.Fatal(err)
	}
	if err := queries.LockExternalIdentityKey(t.Context(), uuidString(provider.ID)+":"+claims.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "select id from app_user where id=$1 for update", owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "delete from external_identity where provider_id=$1 and subject=$2", provider.ID, claims.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "update session set revoked_at=clock_timestamp() where user_id=$1", owner.ID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := NewDatabaseLoginCommitter(pool, auth.NewSessionService(pool, time.Hour)).CommitLogin(t.Context(), provider, claims)
		result <- err
	}()
	deadline, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := pool.QueryRow(deadline, `select exists(
			select 1 from pg_stat_activity
			where datname=current_database()
			  and $1=any(pg_blocking_pids(pid))
			  and wait_event_type='Lock'
			  and position('-- name: GetEnabledOIDCProviderForUpdateByKey :one' in query) = 1
			  and position('from oidc_provider' in lower(query)) > 0
			  and position('for update' in lower(query)) > 0
		)`, tx.Conn().PgConn().PID()).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("login returned before unlink released lock: %v", err)
		case <-deadline.Done():
			t.Fatal("login never waited on the GetEnabledOIDCProviderForUpdateByKey Provider row lock")
		case <-ticker.C:
		}
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("removed deterministic identity unexpectedly logged in")
		}
	case <-deadline.Done():
		t.Fatal("login did not finish")
	}
	var sessions int
	if err := pool.QueryRow(t.Context(), "select count(*) from session where user_id=$1 and revoked_at is null", owner.ID).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("escaped sessions=%d err=%v", sessions, err)
	}
}
