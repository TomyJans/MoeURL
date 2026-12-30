package db_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

const identityLinkAlice = "00000000-0000-0000-0000-000000000201"
const identityLinkBob = "00000000-0000-0000-0000-000000000202"
const identityLinkProvider = "00000000-0000-0000-0000-000000000701"

// TestOIDCIdentityLinkMigrationRoundTrip catches a destructive rollback or lost constraints on reapply.
func TestOIDCIdentityLinkMigrationRoundTrip(t *testing.T) {
	ctx := t.Context()
	database := migrationTestDatabase(t, ctx)
	dir := filepath.Join("..", "..", "migrations")
	require.NoError(t, goose.UpTo(database, dir, 52))
	insertUserGroups(t, ctx, database)
	insertOIDCProvider(t, ctx, database)
	_, err := database.ExecContext(ctx, `
		insert into external_identity (provider_id,subject,user_id,created_at,last_login_at)
		values ($1,'preserved-subject',$2,'2026-01-01T01:02:03.123456Z','2026-01-02T01:02:03.654321Z');
	`, identityLinkProvider, identityLinkAlice)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `
		insert into audit_log (actor_id,resource_type,resource_id,action,changed_fields,created_at)
		values ($1::uuid,'user',$1::text,'credential_change',array['external_identity'],'2026-01-01T01:02:03.123456Z')
	`, identityLinkAlice)
	require.NoError(t, err)
	before := identityLinkPersistentSnapshot(t, ctx, database)

	require.NoError(t, goose.UpTo(database, dir, 53), "the binding-attempt migration must exist")
	assertRelationExists(t, ctx, database, "oidc_identity_link_attempt", true)
	assertRelationExists(t, ctx, database, "oidc_identity_link_attempt_expires_at_state_hash_idx", true)
	var indexDefinition string
	require.NoError(t, database.QueryRowContext(ctx, `select pg_get_indexdef('oidc_identity_link_attempt_expires_at_state_hash_idx'::regclass)`).Scan(&indexDefinition))
	require.Contains(t, indexDefinition, "(expires_at, state_hash)")
	assertIdentityLinkAttemptConstraints(t, ctx, database)
	require.NoError(t, insertIdentityLinkAttempt(ctx, database, nil), "leave an in-flight attempt before rollback")
	require.Equal(t, before, identityLinkPersistentSnapshot(t, ctx, database))

	require.NoError(t, goose.DownTo(database, dir, 52), "in-flight attempts can be discarded")
	assertRelationExists(t, ctx, database, "oidc_identity_link_attempt", false)
	assertRelationExists(t, ctx, database, "oidc_identity_link_attempt_expires_at_state_hash_idx", false)
	require.Equal(t, before, identityLinkPersistentSnapshot(t, ctx, database), "all original identity and audit values must survive Down")

	require.NoError(t, goose.UpTo(database, dir, 53))
	assertIdentityLinkAttemptConstraints(t, ctx, database)
	require.Equal(t, before, identityLinkPersistentSnapshot(t, ctx, database), "reapply must preserve original identity and audit rows")
	var count int
	require.NoError(t, database.QueryRowContext(ctx, `select count(*) from oidc_identity_link_attempt`).Scan(&count))
	require.Zero(t, count, "discarded attempts must not return on reapply")
	t.Log("Up, constraints, in-flight Down, exact identity/audit preservation, and reapply verified")
}

// TestOIDCIdentityLinkMigrationFailureRetry catches partial schema/version changes after failed Up.
func TestOIDCIdentityLinkMigrationFailureRetry(t *testing.T) {
	ctx := t.Context()
	database := migrationTestDatabase(t, ctx)
	dir := filepath.Join("..", "..", "migrations")
	require.NoError(t, goose.UpTo(database, dir, 52))
	_, err := database.ExecContext(ctx, `create table oidc_identity_link_attempt (sentinel integer)`)
	require.NoError(t, err)
	require.ErrorContains(t, goose.UpTo(database, dir, 53), "already exists")
	version, err := goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 52, version)
	assertRelationExists(t, ctx, database, "oidc_identity_link_attempt_expires_at_state_hash_idx", false)
	_, err = database.ExecContext(ctx, `drop table oidc_identity_link_attempt`)
	require.NoError(t, err)
	require.NoError(t, goose.UpTo(database, dir, 53))
	version, err = goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 53, version)
}

// TestOIDCIdentityLinkForeignKeysCascade catches dangling attempts when a provider or owner is removed.
func TestOIDCIdentityLinkForeignKeysCascade(t *testing.T) {
	for _, target := range []string{"oidc_provider", "app_user"} {
		t.Run(target, func(t *testing.T) {
			ctx := t.Context()
			database := migrationTestDatabase(t, ctx)
			require.NoError(t, goose.UpTo(database, filepath.Join("..", "..", "migrations"), 53))
			insertUserGroups(t, ctx, database)
			insertOIDCProvider(t, ctx, database)
			require.NoError(t, insertIdentityLinkAttempt(ctx, database, nil))
			id := identityLinkProvider
			if target == "app_user" {
				id = identityLinkAlice
			}
			_, err := database.ExecContext(ctx, "delete from "+target+" where id=$1", id)
			require.NoError(t, err)
			var count int
			require.NoError(t, database.QueryRowContext(ctx, `select count(*) from oidc_identity_link_attempt`).Scan(&count))
			require.Zero(t, count)
		})
	}
}

func assertIdentityLinkAttemptConstraints(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	fields := []string{"state_hash", "provider_id", "provider_updated_at", "user_id", "session_hash", "nonce_hash", "browser_binding_hash", "verifier_ciphertext", "expires_at", "created_at"}
	for _, field := range fields {
		t.Run("required_"+field, func(t *testing.T) {
			requireIdentityLinkPGError(t, insertIdentityLinkAttempt(ctx, database, map[string]any{field: nil}), "23502")
		})
	}
	for _, field := range []string{"state_hash", "session_hash", "nonce_hash", "browser_binding_hash"} {
		for _, size := range []int{0, 31, 33} {
			t.Run(fmt.Sprintf("%s_%d_bytes", field, size), func(t *testing.T) {
				requireIdentityLinkPGError(t, insertIdentityLinkAttempt(ctx, database, map[string]any{field: bytes.Repeat([]byte{9}, size)}), "23514")
			})
		}
	}
	t.Run("empty_verifier", func(t *testing.T) {
		requireIdentityLinkPGError(t, insertIdentityLinkAttempt(ctx, database, map[string]any{"verifier_ciphertext": []byte{}}), "23514")
	})
	for _, field := range []string{"provider_id", "user_id"} {
		t.Run("missing_"+field, func(t *testing.T) {
			requireIdentityLinkPGError(t, insertIdentityLinkAttempt(ctx, database, map[string]any{field: "00000000-0000-4000-8000-000000000999"}), "23503")
		})
	}
	t.Run("duplicate_state", func(t *testing.T) {
		require.NoError(t, insertIdentityLinkAttempt(ctx, database, nil))
		requireIdentityLinkPGError(t, insertIdentityLinkAttempt(ctx, database, nil), "23505")
		_, err := database.ExecContext(ctx, `delete from oidc_identity_link_attempt`)
		require.NoError(t, err)
	})
}

func insertIdentityLinkAttempt(ctx context.Context, database *sql.DB, overrides map[string]any) error {
	fields := []string{"state_hash", "provider_id", "provider_updated_at", "user_id", "session_hash", "nonce_hash", "browser_binding_hash", "verifier_ciphertext", "expires_at", "created_at"}
	created := time.Date(2026, time.January, 1, 0, 0, 0, 123456000, time.UTC)
	values := []any{bytes.Repeat([]byte{1}, 32), identityLinkProvider, created, identityLinkAlice, bytes.Repeat([]byte{2}, 32), bytes.Repeat([]byte{3}, 32), bytes.Repeat([]byte{4}, 32), []byte{5}, created.Add(5 * time.Minute), created}
	for i, field := range fields {
		if value, ok := overrides[field]; ok {
			values[i] = value
		}
	}
	_, err := database.ExecContext(ctx, "insert into oidc_identity_link_attempt ("+strings.Join(fields, ",")+") values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)", values...)
	return err
}

func requireIdentityLinkPGError(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, code, pgErr.Code)
}

func identityLinkPersistentSnapshot(t *testing.T, ctx context.Context, database *sql.DB) string {
	t.Helper()
	var snapshot string
	require.NoError(t, database.QueryRowContext(ctx, `select jsonb_build_object(
		'identities',(select coalesce(jsonb_agg(to_jsonb(e) order by provider_id,subject),'[]'::jsonb) from external_identity e),
		'audits',(select coalesce(jsonb_agg(to_jsonb(a) order by id),'[]'::jsonb) from audit_log a)
	)::text`).Scan(&snapshot))
	return snapshot
}

// TestOIDCIdentityLinkAttemptQueries catches client-controlled TTL, dropped binding data, or repeat consumption.
func TestOIDCIdentityLinkAttemptQueries(t *testing.T) {
	ctx := t.Context()
	pool, queries := identityLinkQueryFixture(t)
	provider := createIdentityLinkTestProvider(t, queries, "company", "Company SSO", true)
	params := identityLinkAttemptParams(provider)
	var before, after time.Time
	require.NoError(t, pool.QueryRow(ctx, `select clock_timestamp()`).Scan(&before))
	attempt, err := queries.CreateOIDCIdentityLinkAttempt(ctx, params)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `select clock_timestamp()`).Scan(&after))
	require.Equal(t, 5*time.Minute, attempt.ExpiresAt.Time.Sub(attempt.CreatedAt.Time))
	require.False(t, attempt.CreatedAt.Time.Before(before))
	require.False(t, attempt.CreatedAt.Time.After(after))
	require.Equal(t, params.ProviderUpdatedAt, attempt.ProviderUpdatedAt, "preserve all timestamp microseconds")
	require.Equal(t, identityLinkAlice, uuid.UUID(attempt.UserID.Bytes).String())
	aliceSessionHash := sha256.Sum256([]byte("alice-session"))
	require.Equal(t, aliceSessionHash[:], attempt.SessionHash)
	aliceReplacementHash := sha256.Sum256([]byte("alice-session-replacement"))
	require.NotEqual(t, aliceReplacementHash[:], attempt.SessionHash, "another Session for the same user cannot match")

	consume := sqlc.ConsumeOIDCIdentityLinkAttemptParams{StateHash: params.StateHash, BrowserBindingHash: bytes.Repeat([]byte{9}, 32)}
	_, err = queries.ConsumeOIDCIdentityLinkAttempt(ctx, consume)
	require.ErrorIs(t, err, pgx.ErrNoRows, "wrong browser must leave the original attempt intact")
	consume.StateHash = bytes.Repeat([]byte{9}, 32)
	consume.BrowserBindingHash = params.BrowserBindingHash
	_, err = queries.ConsumeOIDCIdentityLinkAttempt(ctx, consume)
	require.ErrorIs(t, err, pgx.ErrNoRows)
	consume.StateHash = params.StateHash
	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			<-start
			consumed, consumeErr := queries.ConsumeOIDCIdentityLinkAttempt(ctx, consume)
			if consumeErr == nil {
				if !bytes.Equal(consumed.SessionHash, aliceSessionHash[:]) || consumed.ProviderUpdatedAt != params.ProviderUpdatedAt || consumed.DatabaseTime.Time.Before(before) || consumed.DatabaseTime.Time.Before(consumed.CreatedAt.Time) || !bytes.Equal(consumed.VerifierCiphertext, params.VerifierCiphertext) || !bytes.Equal(consumed.NonceHash, params.NonceHash) || consumed.UserID != params.UserID || consumed.ProviderID != params.ProviderID {
					consumeErr = fmt.Errorf("consumed attempt lost the original binding or database clock")
				}
			}
			results <- consumeErr
		})
	}
	close(start)
	workers.Wait()
	close(results)
	successes, missing := 0, 0
	for consumeErr := range results {
		if consumeErr == nil {
			successes++
		} else if errors.Is(consumeErr, pgx.ErrNoRows) {
			missing++
		} else {
			require.NoError(t, consumeErr)
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, missing)
	_, err = queries.ConsumeOIDCIdentityLinkAttempt(ctx, consume)
	require.ErrorIs(t, err, pgx.ErrNoRows)

	_, err = queries.CreateOIDCIdentityLinkAttempt(ctx, params)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `update oidc_identity_link_attempt set expires_at=clock_timestamp()-interval '1 microsecond'`)
	require.NoError(t, err)
	expired, err := queries.ConsumeOIDCIdentityLinkAttempt(ctx, consume)
	require.NoError(t, err)
	require.False(t, expired.ExpiresAt.Time.After(expired.DatabaseTime.Time), "callback can reject expiry using the database clock")
	_, err = queries.ConsumeOIDCIdentityLinkAttempt(ctx, consume)
	require.ErrorIs(t, err, pgx.ErrNoRows, "an expired consumed attempt is still single-use")
}

// TestOIDCIdentityLinkCleanupSkipsLocksAndCapsBatch catches unbounded cleanup, lock waits, or premature expiry.
func TestOIDCIdentityLinkCleanupSkipsLocksAndCapsBatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, queries := identityLinkQueryFixture(t)
	provider := createIdentityLinkTestProvider(t, queries, "company", "Company SSO", true)
	_, err := pool.Exec(ctx, `
		insert into oidc_identity_link_attempt
		(state_hash,provider_id,provider_updated_at,user_id,session_hash,nonce_hash,browser_binding_hash,verifier_ciphertext,expires_at,created_at)
		select decode(lpad(to_hex(n),64,'0'),'hex'),$1,$2,$3,decode(repeat('02',32),'hex'),decode(repeat('03',32),'hex'),
		decode(repeat('04',32),'hex'),decode('05','hex'),'2000-01-01'::timestamptz + n*interval '1 microsecond','2000-01-01'::timestamptz
		from generate_series(1,620) n
	`, provider.ID, provider.UpdatedAt, uuidToPgtype(uuid.MustParse(identityLinkAlice)))
	require.NoError(t, err)
	live := identityLinkAttemptParams(provider)
	live.StateHash = bytes.Repeat([]byte{255}, 32)
	_, err = queries.CreateOIDCIdentityLinkAttempt(ctx, live)
	require.NoError(t, err)
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	_, err = tx.Exec(ctx, `select state_hash from oidc_identity_link_attempt order by expires_at,state_hash limit 20 for update`)
	require.NoError(t, err)
	deleted, err := queries.DeleteExpiredOIDCIdentityLinkAttempts(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 500, deleted)
	var locked, newest int
	require.NoError(t, pool.QueryRow(ctx, `select count(*) from oidc_identity_link_attempt where state_hash<=decode(lpad(to_hex(20),64,'0'),'hex')`).Scan(&locked))
	require.Equal(t, 20, locked)
	require.NoError(t, pool.QueryRow(ctx, `select count(*) from oidc_identity_link_attempt where state_hash>decode(lpad(to_hex(520),64,'0'),'hex') and expires_at<'2001-01-01'`).Scan(&newest))
	require.Equal(t, 100, newest, "oldest unlocked rows must be removed first")
	require.NoError(t, tx.Rollback(ctx))
	deleted, err = queries.DeleteExpiredOIDCIdentityLinkAttempts(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 120, deleted)
	deleted, err = queries.DeleteExpiredOIDCIdentityLinkAttempts(ctx)
	require.NoError(t, err)
	require.Zero(t, deleted)
	var remaining []byte
	require.NoError(t, pool.QueryRow(ctx, `select state_hash from oidc_identity_link_attempt`).Scan(&remaining))
	require.Equal(t, live.StateHash, remaining)
}

// TestOIDCIdentityLinkDirectoryAndOwnerQueries catches disclosure of another user's deleted-provider bindings.
func TestOIDCIdentityLinkDirectoryAndOwnerQueries(t *testing.T) {
	ctx := t.Context()
	pool, queries := identityLinkQueryFixture(t)
	active := createIdentityLinkTestProvider(t, queries, "alpha", "Shared name", true)
	createIdentityLinkTestProvider(t, queries, "beta", "Shared name", false)
	deletedOwn := createIdentityLinkTestProvider(t, queries, "old-own", "Old own", true)
	deletedOther := createIdentityLinkTestProvider(t, queries, "old-other", "Old other", true)
	deletedUnbound := createIdentityLinkTestProvider(t, queries, "old-unbound", "Old unbound", true)
	for _, binding := range []struct {
		provider pgtype.UUID
		owner    string
		subject  string
	}{{active.ID, identityLinkAlice, "alice-active"}, {deletedOwn.ID, identityLinkAlice, "alice-old"}, {deletedOther.ID, identityLinkBob, "bob-old"}} {
		require.NoError(t, queries.CreateExternalIdentity(ctx, sqlc.CreateExternalIdentityParams{ProviderID: binding.provider, UserID: uuidToPgtype(uuid.MustParse(binding.owner)), Subject: binding.subject}))
	}
	_, err := pool.Exec(ctx, `update oidc_provider set deleted_at=clock_timestamp() where id=any($1::uuid[])`, []pgtype.UUID{deletedOwn.ID, deletedOther.ID, deletedUnbound.ID})
	require.NoError(t, err)
	rows, err := queries.ListOIDCIdentityLinkProviders(ctx, uuidToPgtype(uuid.MustParse(identityLinkAlice)))
	require.NoError(t, err)
	require.Equal(t, []sqlc.ListOIDCIdentityLinkProvidersRow{
		{Key: "old-own", DisplayName: "Old own", Available: false, Linked: true},
		{Key: "alpha", DisplayName: "Shared name", Available: true, Linked: true},
		{Key: "beta", DisplayName: "Shared name", Available: false, Linked: false},
	}, rows)
	bobRows, err := queries.ListOIDCIdentityLinkProviders(ctx, uuidToPgtype(uuid.MustParse(identityLinkBob)))
	require.NoError(t, err)
	require.Equal(t, []sqlc.ListOIDCIdentityLinkProvidersRow{
		{Key: "old-other", DisplayName: "Old other", Available: false, Linked: true},
		{Key: "alpha", DisplayName: "Shared name", Available: true, Linked: false},
		{Key: "beta", DisplayName: "Shared name", Available: false, Linked: false},
	}, bobRows)
	bound, err := queries.GetOIDCIdentityLinkForUserProvider(ctx, sqlc.GetOIDCIdentityLinkForUserProviderParams{ProviderID: active.ID, UserID: uuidToPgtype(uuid.MustParse(identityLinkAlice))})
	require.NoError(t, err)
	require.Equal(t, "alice-active", bound.Subject)
	_, err = queries.GetOIDCIdentityLinkForUserProvider(ctx, sqlc.GetOIDCIdentityLinkForUserProviderParams{ProviderID: active.ID, UserID: uuidToPgtype(uuid.MustParse(identityLinkBob))})
	require.ErrorIs(t, err, pgx.ErrNoRows)

	account, err := queries.GetPasswordAccountBySession(ctx, "alice-session")
	require.NoError(t, err)
	require.Equal(t, identityLinkAlice, account.UserID)
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	lockedQueries := queries.WithTx(tx)
	_, err = lockedQueries.GetPasswordAccountForUpdate(ctx, identityLinkAlice)
	require.NoError(t, err)
	_, err = lockedQueries.GetPasswordSessionForUpdate(ctx, sqlc.GetPasswordSessionForUpdateParams{SessionID: "bob-session", UserID: identityLinkAlice})
	require.ErrorIs(t, err, pgx.ErrNoRows, "another actor's Session cannot satisfy the binding precondition")
	_, err = lockedQueries.GetPasswordSessionForUpdate(ctx, sqlc.GetPasswordSessionForUpdateParams{SessionID: "alice-session", UserID: identityLinkAlice})
	require.NoError(t, err)
	require.NoError(t, tx.Rollback(ctx))
	_, err = pool.Exec(ctx, `update session set revoked_at=clock_timestamp() where id='alice-session'`)
	require.NoError(t, err)
	_, err = queries.GetPasswordAccountBySession(ctx, "alice-session")
	require.ErrorIs(t, err, pgx.ErrNoRows)
}

// TestOIDCIdentityLinkAuditTransaction catches independent credential audit writes or sensitive metadata.
func TestOIDCIdentityLinkAuditTransaction(t *testing.T) {
	ctx := t.Context()
	pool, queries := identityLinkQueryFixture(t)
	provider := createIdentityLinkTestProvider(t, queries, "company", "Company SSO", true)
	alice := uuidToPgtype(uuid.MustParse(identityLinkAlice))
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	lockedQueries := queries.WithTx(tx)
	require.NoError(t, lockedQueries.CreateExternalIdentity(ctx, sqlc.CreateExternalIdentityParams{ProviderID: provider.ID, UserID: alice, Subject: "private-subject"}))
	require.NoError(t, lockedQueries.CreateOIDCIdentityLinkAudit(ctx, identityLinkAlice))
	require.NoError(t, tx.Commit(ctx))
	var actor, resourceType, resourceID, action string
	var fields []string
	require.NoError(t, pool.QueryRow(ctx, `select actor_id::text,resource_type,resource_id,action,changed_fields from audit_log`).Scan(&actor, &resourceType, &resourceID, &action, &fields))
	require.Equal(t, identityLinkAlice, actor)
	require.Equal(t, identityLinkAlice, resourceID)
	require.Equal(t, "user", resourceType)
	require.Equal(t, "credential_change", action)
	require.Equal(t, []string{"external_identity"}, fields)

	_, err = pool.Exec(ctx, `create function reject_identity_link_audit() returns trigger language plpgsql as $$ begin raise exception 'audit unavailable'; end $$;
		create trigger reject_identity_link_audit before insert on audit_log for each row execute function reject_identity_link_audit()`)
	require.NoError(t, err)
	tx2, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx2.Rollback(context.Background()) })
	failedQueries := queries.WithTx(tx2)
	require.NoError(t, failedQueries.CreateExternalIdentity(ctx, sqlc.CreateExternalIdentityParams{ProviderID: provider.ID, UserID: uuidToPgtype(uuid.MustParse(identityLinkBob)), Subject: "second-subject"}))
	require.ErrorContains(t, failedQueries.CreateOIDCIdentityLinkAudit(ctx, identityLinkBob), "audit unavailable")
	require.NoError(t, tx2.Rollback(ctx))
	var identities, audits int
	require.NoError(t, pool.QueryRow(ctx, `select (select count(*) from external_identity),(select count(*) from audit_log)`).Scan(&identities, &audits))
	require.Equal(t, 1, identities, "failed audit must allow the owner transaction to roll back the new binding")
	require.Equal(t, 1, audits)
}

func identityLinkQueryFixture(t *testing.T) (*pgxpool.Pool, *sqlc.Queries) {
	t.Helper()
	pool := sqlcTestPool(t, t.Context())
	_, err := pool.Exec(t.Context(), `
		insert into user_group (id,key,name,description,permissions,builtin,created_at,updated_at)
		values ('00000000-0000-0000-0000-000000000002','user','User','','[]'::jsonb,true,now(),now());
		insert into app_user (id,username,password_hash,nickname,group_id,status,builtin,created_at,updated_at)
		values ('00000000-0000-0000-0000-000000000201','alice','hash','Alice','00000000-0000-0000-0000-000000000002','active',false,now(),now()),
		('00000000-0000-0000-0000-000000000202','bob','hash','Bob','00000000-0000-0000-0000-000000000002','active',false,now(),now());
		insert into session (id,user_id,expires_at,last_seen_at,created_at)
		values ('alice-session','00000000-0000-0000-0000-000000000201',now()+interval '1 hour',now(),now()),
		('alice-session-replacement','00000000-0000-0000-0000-000000000201',now()+interval '1 hour',now(),now()),
		('bob-session','00000000-0000-0000-0000-000000000202',now()+interval '1 hour',now(),now())
	`)
	require.NoError(t, err)
	return pool, sqlc.New(pool)
}

func createIdentityLinkTestProvider(t *testing.T, queries *sqlc.Queries, key, name string, enabled bool) sqlc.OidcProvider {
	t.Helper()
	provider, err := queries.CreateOIDCProvider(t.Context(), sqlc.CreateOIDCProviderParams{
		ID: uuidToPgtype(uuid.New()), Key: key, DisplayName: name, IssuerUrl: "https://id.example.com", ClientID: "moeurl",
		ClientSecretCiphertext: []byte{1}, AuthorizationEndpoint: "https://id.example.com/auth", TokenEndpoint: "https://id.example.com/token",
		JwksUri: "https://id.example.com/jwks", AllowedEmailDomains: []byte(`["example.com"]`), Enabled: enabled,
	})
	require.NoError(t, err)
	return provider
}

func identityLinkAttemptParams(provider sqlc.OidcProvider) sqlc.CreateOIDCIdentityLinkAttemptParams {
	sessionHash := sha256.Sum256([]byte("alice-session"))
	return sqlc.CreateOIDCIdentityLinkAttemptParams{
		StateHash: bytes.Repeat([]byte{1}, 32), ProviderID: provider.ID, ProviderUpdatedAt: provider.UpdatedAt,
		UserID: uuidToPgtype(uuid.MustParse(identityLinkAlice)), SessionHash: sessionHash[:], NonceHash: bytes.Repeat([]byte{3}, 32),
		BrowserBindingHash: bytes.Repeat([]byte{4}, 32), VerifierCiphertext: []byte{5, 6, 7},
	}
}
