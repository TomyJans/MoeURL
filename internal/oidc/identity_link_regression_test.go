package oidc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestIdentityLinkCallbackProofFailuresAreConsumed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(*testing.T, *identityLinkFixture, *IdentityLinkStart)
		session string
		want    error
	}{
		{name: "missing browser keeps attempt", mutate: func(_ *testing.T, _ *identityLinkFixture, s *IdentityLinkStart) { s.BrowserBinding = "" }, want: ErrLoginFailed},
		{name: "wrong browser keeps attempt", mutate: func(_ *testing.T, _ *identityLinkFixture, s *IdentityLinkStart) { s.BrowserBinding = "wrong" }, want: ErrLoginFailed},
		{name: "expired consumed", mutate: func(t *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			_, err := f.pool.Exec(t.Context(), `update oidc_identity_link_attempt set expires_at=clock_timestamp()-interval '1 second'`)
			require.NoError(t, err)
		}, want: ErrLoginFailed},
		{name: "changed provider version", mutate: func(t *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			_, err := f.pool.Exec(t.Context(), `update oidc_provider set updated_at=updated_at+interval '1 microsecond'`)
			require.NoError(t, err)
		}, want: ErrLoginFailed},
		{name: "corrupt verifier", mutate: func(t *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			_, err := f.pool.Exec(t.Context(), `update oidc_identity_link_attempt set verifier_ciphertext='\x01'`)
			require.NoError(t, err)
		}, want: ErrLoginFailed},
		{name: "bad nonce", mutate: func(_ *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) { f.protocol.claims.Nonce = "other" }, want: ErrLoginFailed},
		{name: "upstream failure", mutate: func(_ *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			f.protocol.exchangeErr = errors.New("sensitive upstream response")
		}, want: ErrLoginFailed},
		{name: "empty subject", mutate: func(_ *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) { f.protocol.claims.Subject = "" }, want: ErrIdentityNotAllowed},
		{name: "long subject", mutate: func(_ *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			f.protocol.claims.Subject = strings.Repeat("a", 1025)
		}, want: ErrIdentityNotAllowed},
		{name: "invalid subject", mutate: func(_ *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			f.protocol.claims.Subject = string([]byte{255})
		}, want: ErrIdentityNotAllowed},
		{name: "unverified mailbox", mutate: func(_ *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			f.protocol.claims.EmailVerified = false
		}, want: ErrIdentityNotAllowed},
		{name: "wrong domain", mutate: func(_ *testing.T, f *identityLinkFixture, _ *IdentityLinkStart) {
			f.protocol.claims.Email = "person@other.example"
		}, want: ErrIdentityNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			start := f.start(t)
			tc.mutate(t, f, &start)
			require.ErrorIs(t, f.callback(t, start), tc.want)
			require.Zero(t, f.count(t, "external_identity"))
			if strings.Contains(tc.name, "keeps attempt") {
				require.Equal(t, 1, f.count(t, "oidc_identity_link_attempt"))
			} else {
				require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
			}
		})
	}
	t.Run("another session for same user", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		start := f.start(t)
		session, err := auth.NewSessionService(f.pool, time.Hour).Create(t.Context(), f.userID)
		require.NoError(t, err)
		f.sessionID = session.ID
		require.ErrorIs(t, f.callback(t, start), auth.ErrInvalidSession)
		require.Zero(t, f.protocol.exchangeCalls)
		require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	})
	t.Run("missing state and code", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		start := f.start(t)
		require.ErrorIs(t, f.service.Callback(t.Context(), f.sessionID, "company", "code", "", start.BrowserBinding), ErrLoginFailed)
		require.Equal(t, 1, f.count(t, "oidc_identity_link_attempt"))
		require.ErrorIs(t, f.service.Callback(t.Context(), f.sessionID, "company", "", f.protocol.state, start.BrowserBinding), ErrLoginFailed)
		require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	})
}

func TestIdentityLinkTwoPendingAttemptsAreIdempotent(t *testing.T) {
	f := newIdentityLinkFixture(t)
	first := f.start(t)
	firstState, firstNonce := f.protocol.state, f.protocol.nonce
	second := f.start(t)
	secondState, secondNonce := f.protocol.state, f.protocol.nonce
	f.protocol.state = firstState
	f.protocol.claims.Nonce = firstNonce
	require.NoError(t, f.callback(t, first))
	var before string
	require.NoError(t, f.pool.QueryRow(t.Context(), `select to_jsonb(e)::text from external_identity e`).Scan(&before))
	f.protocol.state = secondState
	f.protocol.claims.Nonce = secondNonce
	require.NoError(t, f.callback(t, second))
	var after string
	require.NoError(t, f.pool.QueryRow(t.Context(), `select to_jsonb(e)::text from external_identity e`).Scan(&after))
	require.Equal(t, before, after)
	require.Equal(t, 1, f.count(t, "audit_log"))
}

// Both unique dimensions must resolve under real competing transactions to one success and one conflict.
func TestIdentityLinkConcurrentUniqueOwnership(t *testing.T) {
	for _, sameUser := range []bool{false, true} {
		t.Run(fmt.Sprint(sameUser), func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			a := f.start(t)
			aState, aNonce := f.protocol.state, f.protocol.nonce
			secondUser, secondSession := f.userID, f.sessionID
			if !sameUser {
				secondUser = uuid.NewString()
				_, err := f.pool.Exec(t.Context(), `insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) select $1::text::uuid,$1::text,nickname,password_hash,group_id,status,builtin,created_at,updated_at from app_user where id=$2`, secondUser, f.userID)
				require.NoError(t, err)
				session, err := auth.NewSessionService(f.pool, time.Hour).Create(t.Context(), secondUser)
				require.NoError(t, err)
				secondSession = session.ID
			}
			p2 := &protocolStub{claims: IdentityClaims{Subject: "new-subject", Email: "person@example.com", EmailVerified: true}}
			if sameUser {
				p2.claims.Subject = "other-subject"
			}
			s2 := NewIdentityLinkService(f.pool, auth.NewService(f.pool, time.Hour), p2, f.service.secrets, "https://links.example.com", false)
			b, err := s2.Start(t.Context(), secondSession, secondUser, "company", " raw password ")
			require.NoError(t, err)
			p2.claims.Nonce = p2.nonce
			f.protocol.state = aState
			f.protocol.claims.Nonce = aNonce
			ready, release := make(chan struct{}, 2), make(chan struct{})
			f.service.protocol = &linkProtocolHook{base: f.protocol, hook: func() { ready <- struct{}{}; <-release }}
			s2.protocol = &linkProtocolHook{base: p2, hook: func() { ready <- struct{}{}; <-release }}
			results := make(chan error, 2)
			go func() { results <- f.callback(t, a) }()
			go func() {
				results <- s2.Callback(t.Context(), secondSession, "company", "code", p2.state, b.BrowserBinding)
			}()
			for range 2 {
				select {
				case <-ready:
				case <-time.After(10 * time.Second):
					t.Fatal("callback did not reach exchange gate")
				}
			}
			close(release)
			one, two := <-results, <-results
			require.True(t, (one == nil && errors.Is(two, ErrIdentityLinkConflict)) || (two == nil && errors.Is(one, ErrIdentityLinkConflict)), "results %v / %v", one, two)
			require.Equal(t, 1, f.count(t, "external_identity"))
			require.Equal(t, 1, f.count(t, "audit_log"))
		})
	}
}

func waitIdentityLinkLock(t *testing.T, f *identityLinkFixture, fragment string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		var n int
		require.NoError(t, f.pool.QueryRow(ctx, `select count(*) from pg_stat_activity where datname=current_database() and wait_event_type='Lock' and query like $1`, "%"+fragment+"%").Scan(&n))
		if n > 0 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("callback did not reach database lock")
		case <-ticker.C:
		}
	}
}

func TestIdentityLinkLocksRecheckConcurrentRevocationAndProviderChanges(t *testing.T) {
	for _, providerFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(providerFirst), func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			start := f.start(t)
			holder, err := f.pool.Begin(t.Context())
			require.NoError(t, err)
			defer func() { _ = holder.Rollback(context.Background()) }()
			fragment := "GetPasswordAccountForUpdate"
			if providerFirst {
				_, err = holder.Exec(t.Context(), `select id from oidc_provider for update`)
				fragment = "GetEnabledOIDCProviderForUpdateByKey"
			} else {
				_, err = holder.Exec(t.Context(), `select id from app_user for update`)
			}
			require.NoError(t, err)
			result := make(chan error, 1)
			go func() { result <- f.callback(t, start) }()
			waitIdentityLinkLock(t, f, fragment)
			if providerFirst {
				_, err = holder.Exec(t.Context(), `update oidc_provider set updated_at=updated_at+interval '1 microsecond'`)
			} else {
				_, err = holder.Exec(t.Context(), `update session set revoked_at=clock_timestamp()`)
			}
			require.NoError(t, err)
			require.NoError(t, holder.Commit(t.Context()))
			if providerFirst {
				require.ErrorIs(t, <-result, ErrLoginFailed)
			} else {
				require.ErrorIs(t, <-result, auth.ErrInvalidSession)
			}
			require.Zero(t, f.count(t, "external_identity"))
		})
	}
	t.Run("callback commits before revocation", func(t *testing.T) {
		f := newIdentityLinkFixture(t)
		start := f.start(t)
		require.NoError(t, f.callback(t, start))
		_, err := f.pool.Exec(t.Context(), `update oidc_provider set enabled=false; update session set revoked_at=clock_timestamp()`)
		require.NoError(t, err)
		require.Equal(t, 1, f.count(t, "external_identity"))
		require.Equal(t, 1, f.count(t, "audit_log"))
	})
}

func TestIdentityLinkInitialAdminAndMappingHaveNoOtherSideEffects(t *testing.T) {
	f := newIdentityLinkFixture(t)
	_, err := f.pool.Exec(t.Context(), `update user_group set key='admin' where key='user'`)
	require.NoError(t, err)
	configureIdentityLinkGroupMapping(t, f, "admin")
	before := linkSnapshot(t, f.pool)
	start := f.start(t)
	f.protocol.claims.Groups = []string{"admin"}
	require.NoError(t, f.callback(t, start))
	require.Equal(t, before, linkSnapshot(t, f.pool))
	require.Zero(t, f.count(t, "oidc_identity_group_membership"))
}

func TestIdentityLinkCleanupBoundAndLifecycle(t *testing.T) {
	for _, tc := range []struct {
		count int64
		err   error
		want  int
	}{{500, nil, 4}, {499, nil, 1}, {0, errors.New("failed"), 1}} {
		calls := 0
		err := runIdentityLinkCleanupCycle(t.Context(), func(context.Context) (int64, error) { calls++; return tc.count, tc.err })
		require.ErrorIs(t, err, tc.err)
		require.Equal(t, tc.want, calls)
	}
	f := newIdentityLinkFixture(t)
	f.service.RunIdentityLinkAttemptCleanup(t.Context(), 0, nil)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	f.service.RunIdentityLinkAttemptCleanup(canceled, time.Hour, nil)
	first := f.start(t)
	_ = first
	_, err := f.pool.Exec(t.Context(), `update oidc_identity_link_attempt set expires_at=clock_timestamp()-interval '1 second'`)
	require.NoError(t, err)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { f.service.RunIdentityLinkAttemptCleanup(ctx, time.Millisecond, slog.Default()); close(done) }()
	require.Eventually(t, func() bool { return f.count(t, "oidc_identity_link_attempt") == 0 }, 10*time.Second, 5*time.Millisecond)
	stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not stop")
	}
}

// These wrappers fail a database boundary while keeping all other reads, locks, writes and rollback real.
type linkFaultDB struct {
	identityLinkDatabase
	pattern       string
	err           error
	begin, commit bool
	remaining     int
}

func (d *linkFaultDB) hit(sql string) bool {
	if d.pattern != "" && strings.Contains(sql, d.pattern) {
		if d.remaining > 0 {
			d.remaining--
			return false
		}
		return true
	}
	return false
}
func (d *linkFaultDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if d.hit(sql) {
		return linkErrorRow{d.err}
	}
	return d.identityLinkDatabase.QueryRow(ctx, sql, args...)
}
func (d *linkFaultDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if d.hit(sql) {
		return nil, d.err
	}
	return d.identityLinkDatabase.Query(ctx, sql, args...)
}
func (d *linkFaultDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if d.hit(sql) {
		return pgconn.CommandTag{}, d.err
	}
	return d.identityLinkDatabase.Exec(ctx, sql, args...)
}
func (d *linkFaultDB) Begin(ctx context.Context) (pgx.Tx, error) {
	if d.begin {
		return nil, d.err
	}
	tx, err := d.identityLinkDatabase.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &linkFaultTx{Tx: tx, parent: d}, nil
}

type linkFaultTx struct {
	pgx.Tx
	parent *linkFaultDB
}

func (d *linkFaultTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if d.parent.hit(sql) {
		return linkErrorRow{d.parent.err}
	}
	return d.Tx.QueryRow(ctx, sql, args...)
}
func (d *linkFaultTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if d.parent.hit(sql) {
		return pgconn.CommandTag{}, d.parent.err
	}
	return d.Tx.Exec(ctx, sql, args...)
}
func (d *linkFaultTx) Commit(ctx context.Context) error {
	if d.parent.commit {
		return d.parent.err
	}
	return d.Tx.Commit(ctx)
}

type linkErrorRow struct{ err error }

func (r linkErrorRow) Scan(...any) error { return r.err }

func TestIdentityLinkDatabaseFailuresRollback(t *testing.T) {
	for _, stage := range []string{"list account", "list providers", "list runtime", "start account", "start provider", "start begin", "start provider lock", "start actor", "start session", "start slot", "start insert", "start commit", "callback consume", "callback provider", "callback begin", "callback audit context", "callback provider lock", "callback advisory", "callback actor", "callback session", "callback owner", "callback slot", "callback insert", "callback audit", "callback commit"} {
		t.Run(stage, func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			var start IdentityLinkStart
			if strings.HasPrefix(stage, "callback") {
				start = f.start(t)
			}
			fault := errors.New("private database details")
			patterns := map[string]string{"account": "GetPasswordAccountBySession", "providers": "ListOIDCIdentityLinkProviders", "runtime": "GetEnabledOIDCProviderByKey", "provider": "GetEnabledOIDCProviderByKey", "provider lock": "GetEnabledOIDCProviderForUpdateByKey", "actor": "GetPasswordAccountForUpdate", "session": "GetPasswordSessionForUpdate", "slot": "GetOIDCIdentityLinkForUserProvider", "insert": "CreateOIDCIdentityLinkAttempt", "consume": "ConsumeOIDCIdentityLinkAttempt", "audit context": "set_config", "advisory": "LockExternalIdentityKey", "owner": "GetExternalIdentityUser", "audit": "CreateOIDCIdentityLinkAudit"}
			action, part, _ := strings.Cut(stage, " ")
			pattern := patterns[part]
			if action == "callback" && part == "insert" {
				pattern = "CreateExternalIdentity"
			}
			db := &linkFaultDB{identityLinkDatabase: f.pool, pattern: pattern, err: fault, begin: part == "begin", commit: part == "commit"}
			f.service.database = db
			var err error
			switch action {
			case "list":
				_, err = f.service.List(t.Context(), f.sessionID, f.userID)
			case "start":
				_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
			case "callback":
				err = f.callback(t, start)
			}
			require.ErrorIs(t, err, fault)
			require.Zero(t, f.count(t, "external_identity"))
			require.Zero(t, f.count(t, "audit_log"))
			if action == "start" {
				require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
			}
		})
	}
}

func TestIdentityLinkUniqueConstraintLastDefense(t *testing.T) {
	f := newIdentityLinkFixture(t)
	start := f.start(t)
	f.service.database = &linkFaultDB{identityLinkDatabase: f.pool, pattern: "CreateExternalIdentity", err: &pgconn.PgError{Code: "23505"}}
	require.ErrorIs(t, f.callback(t, start), ErrIdentityLinkConflict)
	require.Zero(t, f.count(t, "external_identity"))
	require.Zero(t, f.count(t, "audit_log"))
}

func TestIdentityLinkCleanupLogsSanitizedDatabaseFailure(t *testing.T) {
	f := newIdentityLinkFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var logs bytes.Buffer
	notified := make(chan struct{}, 1)
	f.service.database = &linkCleanupFailDB{identityLinkDatabase: f.pool, notified: notified}
	done := make(chan struct{})
	go func() {
		f.service.RunIdentityLinkAttemptCleanup(ctx, time.Millisecond, slog.New(slog.NewJSONHandler(&logs, nil)))
		close(done)
	}()
	for range 2 {
		select {
		case <-notified:
		case <-time.After(10 * time.Second):
			t.Fatal("cleanup did not reach database")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup failed to stop")
	}
	require.Contains(t, logs.String(), "oidc_identity_link_cleanup_failed")
	require.NotContains(t, logs.String(), "private failure")
}

type linkCleanupFailDB struct {
	identityLinkDatabase
	notified chan struct{}
}

func TestIdentityLinkCleanupNotificationDoesNotBlock(t *testing.T) {
	notified := make(chan struct{}, 1)
	notified <- struct{}{}
	db := &linkCleanupFailDB{notified: notified}
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() { defer close(finished); _, err := db.Exec(t.Context(), "cleanup"); done <- err }()
	t.Cleanup(func() {
		select {
		case <-notified:
		default:
		}
		<-finished
	})
	select {
	case err := <-done:
		require.EqualError(t, err, "private failure")
	case <-time.After(time.Second):
		t.Fatal("cleanup notification blocked on a full channel")
	}
}

func (d *linkCleanupFailDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	select {
	case d.notified <- struct{}{}:
	default:
	}
	return pgconn.CommandTag{}, errors.New("private failure")
}

// An audit storage constraint failure must remain infrastructure failure and roll the new identity back.
func TestIdentityLinkAuditUniqueFailureIsNotIdentityConflict(t *testing.T) {
	f := newIdentityLinkFixture(t)
	start := f.start(t)
	fault := &pgconn.PgError{Code: "23505", ConstraintName: "audit_storage_fault"}
	f.service.database = &linkFaultDB{identityLinkDatabase: f.pool, pattern: "CreateOIDCIdentityLinkAudit", err: fault}
	err := f.callback(t, start)
	require.ErrorIs(t, err, fault)
	require.NotErrorIs(t, err, ErrIdentityLinkConflict)
	require.Zero(t, f.count(t, "external_identity"))
	require.Zero(t, f.count(t, "audit_log"))
}
