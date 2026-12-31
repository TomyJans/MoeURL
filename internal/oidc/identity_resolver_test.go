package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestDatabaseIdentityResolverCreatesAndReusesStandardUser verifies deterministic first-login provisioning.
func TestDatabaseIdentityResolverCreatesAndReusesStandardUser(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	resolver := NewDatabaseIdentityResolver(pool)
	claims := IdentityClaims{Subject: "stable-subject", Email: "person@Example.com", EmailVerified: true, Name: "  Person   Name  "}

	first, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatalf("create identity: %v", err)
	}
	second, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatalf("reuse identity: %v", err)
	}
	if first.ID != second.ID || first.GroupKey != permission.GroupUser || first.Nickname != "Person Name" {
		t.Fatalf("resolved users: first=%#v second=%#v", first, second)
	}
	var users, identities int
	if err := pool.QueryRow(t.Context(), `select count(*) from app_user`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `select count(*) from external_identity`).Scan(&identities); err != nil {
		t.Fatalf("count identities: %v", err)
	}
	if users != 1 || identities != 1 {
		t.Fatalf("row counts: users=%d identities=%d", users, identities)
	}
}

// TestDatabaseIdentityResolverReplacesOnlyCurrentOIDCGroupSource verifies
// callback synchronization revokes stale mapped groups without touching manual
// supplemental membership.
func TestDatabaseIdentityResolverReplacesOnlyCurrentOIDCGroupSource(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	staffID, supportID, manualID := uuid.New(), uuid.New(), uuid.New()
	staffKey, supportKey, manualKey := uuid.New(), uuid.New(), uuid.New()
	for _, group := range []struct {
		id   uuid.UUID
		key  string
		name string
	}{
		{id: staffID, key: staffKey.String(), name: "Staff"},
		{id: supportID, key: supportKey.String(), name: "Support"},
		{id: manualID, key: manualKey.String(), name: "Manual"},
	} {
		if _, err := pool.Exec(t.Context(), `insert into user_group (id, key, name, permissions, builtin, created_at, updated_at) values ($1, $2, $3, '[]', false, now(), now())`, group.id, group.key, group.name); err != nil {
			t.Fatalf("seed custom group %s: %v", group.key, err)
		}
	}
	provider.GroupMapping = GroupMappingConfig{
		Enabled: true, ClaimName: "groups",
		Mappings: []GroupMappingRule{{ExternalValue: "staff", GroupKey: staffKey.String()}, {ExternalValue: "support", GroupKey: supportKey.String()}},
	}
	encodedMapping, err := json.Marshal(provider.GroupMapping)
	if err != nil {
		t.Fatalf("marshal mapping: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `update oidc_provider set group_mapping = $2 where id = $1 returning updated_at`, provider.ID, encodedMapping).Scan(&provider.UpdatedAt); err != nil {
		t.Fatalf("persist mapping snapshot: %v", err)
	}
	resolver := NewDatabaseIdentityResolver(pool)
	claims := IdentityClaims{Subject: "mapped-subject", Email: "person@example.com", EmailVerified: true, Groups: []string{"staff", "unknown", "staff"}}
	user, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatalf("create mapped identity: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `insert into app_user_group_membership (user_id, user_group_id) values ($1, $2)`, user.ID, manualID); err != nil {
		t.Fatalf("seed manual membership: %v", err)
	}
	claims.Groups = []string{"support"}
	if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); err != nil {
		t.Fatalf("replace mapped identity groups: %v", err)
	}
	var derived, manual int
	if err := pool.QueryRow(t.Context(), `select count(*) from oidc_identity_group_membership where provider_id = $1 and subject = $2 and user_group_id = $3`, provider.ID, claims.Subject, supportID).Scan(&derived); err != nil {
		t.Fatalf("count current derived group: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `select count(*) from oidc_identity_group_membership where provider_id = $1 and subject = $2 and user_group_id = $3`, provider.ID, claims.Subject, staffID).Scan(&manual); err != nil {
		t.Fatalf("count stale derived group: %v", err)
	}
	if derived != 1 || manual != 0 {
		t.Fatalf("derived memberships after replacement: support=%d staff=%d", derived, manual)
	}
	if err := pool.QueryRow(t.Context(), `select count(*) from app_user_group_membership where user_id = $1 and user_group_id = $2`, user.ID, manualID).Scan(&manual); err != nil {
		t.Fatalf("count manual membership: %v", err)
	}
	if manual != 1 {
		t.Fatalf("manual membership count = %d, want 1", manual)
	}
}

// TestDatabaseIdentityResolverRejectsUntrustedFirstLogin verifies rejected identities leave no local account.
func TestDatabaseIdentityResolverRejectsUntrustedFirstLogin(t *testing.T) {
	for _, claims := range []IdentityClaims{
		{Subject: "subject", Email: "person@example.com", EmailVerified: false},
		{Subject: "subject", Email: "person@other.example", EmailVerified: true},
		{Subject: "", Email: "person@example.com", EmailVerified: true},
	} {
		pool := testdb.ProjectMigratedPool(t.Context(), t)
		seedOIDCIdentityTestCatalog(t, pool)
		provider := identityTestProvider(t, pool)
		_, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, claims)
		if !errors.Is(err, ErrIdentityNotAllowed) {
			t.Fatalf("claims %#v error = %v", claims, err)
		}
		var users int
		if err := pool.QueryRow(t.Context(), `select count(*) from app_user`).Scan(&users); err != nil || users != 0 {
			t.Fatalf("users after rejection = %d, err=%v", users, err)
		}
	}
}

// TestDatabaseIdentityResolverRejectsDisabledBoundUser verifies local status remains authoritative.
func TestDatabaseIdentityResolverRejectsDisabledBoundUser(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	resolver := NewDatabaseIdentityResolver(pool)
	claims := IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true}
	user, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatalf("create identity: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `update app_user set status = 'disabled' where id = $1`, user.ID); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("disabled login error = %v", err)
	}
}

// TestDatabaseIdentityResolverRejectsDeletedBoundUser prevents re-provisioning a soft-deleted identity.
func TestDatabaseIdentityResolverRejectsDeletedBoundUser(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	resolver := NewDatabaseIdentityResolver(pool)
	claims := IdentityClaims{Subject: "deleted-subject", Email: "person@example.com", EmailVerified: true}
	user, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatalf("create identity: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `update app_user set deleted_at = now() where id = $1`, user.ID); err != nil {
		t.Fatalf("soft-delete user: %v", err)
	}
	if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("deleted login error = %v, want ErrUserDisabled", err)
	}
	var users, identities int
	if err := pool.QueryRow(t.Context(), `select count(*) from app_user`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if err := pool.QueryRow(t.Context(), `select count(*) from external_identity`).Scan(&identities); err != nil {
		t.Fatalf("count identities: %v", err)
	}
	if users != 1 || identities != 1 {
		t.Fatalf("deleted login changed row counts: users=%d identities=%d", users, identities)
	}
}

// TestDatabaseIdentityResolverRejectsChangedNamespace prevents a stale login attempt from binding under new provider credentials.
func TestDatabaseIdentityResolverRejectsChangedNamespace(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	if _, err := pool.Exec(t.Context(), `update oidc_provider set client_id = 'different-client' where id = $1`, provider.ID); err != nil {
		t.Fatalf("change provider client: %v", err)
	}
	_, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, IdentityClaims{
		Subject: "subject", Email: "person@example.com", EmailVerified: true,
	})
	if !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("changed namespace error = %v, want ErrLoginFailed", err)
	}
	var identities int
	if err := pool.QueryRow(t.Context(), `select count(*) from external_identity`).Scan(&identities); err != nil || identities != 0 {
		t.Fatalf("identities after rejected login = %d, err=%v", identities, err)
	}
}

// TestIdentityBindingSerializesProviderNamespaceUpdate verifies binding holds the provider lock until commit.
func TestIdentityBindingSerializesProviderNamespaceUpdate(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	lock, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin advisory lock: %v", err)
	}
	defer func() { testdb.Rollback(t, lock.Rollback) }()
	lockKey := uuid.UUID(provider.ID.Bytes).String() + ":subject"
	if _, err := lock.Exec(t.Context(), `select pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		t.Fatalf("hold subject lock: %v", err)
	}
	loginDone := make(chan error, 1)
	go func() {
		_, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, IdentityClaims{
			Subject: "subject", Email: "person@example.com", EmailVerified: true,
		})
		loginDone <- err
	}()
	deadline, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var id pgtype.UUID
		err := pool.QueryRow(deadline, `select id from oidc_provider where id = $1 for update nowait`, provider.ID).Scan(&id)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			break
		}
		if err != nil {
			t.Fatalf("inspect provider row lock: %v", err)
		}
		select {
		case <-deadline.Done():
			t.Fatal("identity binding did not lock provider row")
		case <-ticker.C:
		}
	}
	updateTx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin namespace update: %v", err)
	}
	defer func() { testdb.Rollback(t, updateTx.Rollback) }()
	if _, err := updateTx.Exec(t.Context(), `set local lock_timeout = '200ms'`); err != nil {
		t.Fatalf("set update lock timeout: %v", err)
	}
	_, err = updateTx.Exec(t.Context(), `update oidc_provider set client_id = 'different-client' where id = $1`, provider.ID)
	var updateErr *pgconn.PgError
	if !errors.As(err, &updateErr) || updateErr.Code != "55P03" {
		t.Fatalf("concurrent namespace update error = %v, want lock timeout", err)
	}
	if err := updateTx.Rollback(t.Context()); err != nil {
		t.Fatalf("rollback blocked namespace update: %v", err)
	}
	if err := lock.Rollback(t.Context()); err != nil {
		t.Fatalf("release subject lock: %v", err)
	}
	if err := <-loginDone; err != nil {
		t.Fatalf("finish identity binding: %v", err)
	}
	var clientID string
	if err := pool.QueryRow(t.Context(), `select client_id from oidc_provider where id = $1`, provider.ID).Scan(&clientID); err != nil || clientID != "client" {
		t.Fatalf("provider namespace after binding = %q, err=%v", clientID, err)
	}
}

// TestProviderNamespaceUpdateRejectsExistingBinding verifies the transactional update preserves bound subjects.
func TestProviderNamespaceUpdateRejectsExistingBinding(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	if _, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, IdentityClaims{
		Subject: "subject", Email: "person@example.com", EmailVerified: true,
	}); err != nil {
		t.Fatalf("bind identity: %v", err)
	}
	stored, err := sqlc.New(pool).GetOIDCProviderByID(t.Context(), provider.ID)
	if err != nil {
		t.Fatalf("read provider: %v", err)
	}
	store := &transactionalProviderStore{Queries: sqlc.New(pool), pool: pool}
	_, err = store.UpdateOIDCProvider(t.Context(), sqlc.UpdateOIDCProviderParams{
		DisplayName: stored.DisplayName, IssuerUrl: stored.IssuerUrl, ClientID: "different-client",
		ClientSecretCiphertext: stored.ClientSecretCiphertext, AuthorizationEndpoint: stored.AuthorizationEndpoint,
		TokenEndpoint: stored.TokenEndpoint, JwksUri: stored.JwksUri,
		AllowedEmailDomains: stored.AllowedEmailDomains, Enabled: stored.Enabled,
		ID: stored.ID, ExpectedUpdatedAt: stored.UpdatedAt,
	})
	if !errors.Is(err, ErrProviderConflict) {
		t.Fatalf("bound namespace update error = %v, want ErrProviderConflict", err)
	}
	current, err := sqlc.New(pool).GetOIDCProviderByID(t.Context(), provider.ID)
	if err != nil || current.ClientID != stored.ClientID {
		t.Fatalf("provider namespace changed: client=%q err=%v", current.ClientID, err)
	}
}

// TestIdentityResolverPropagatesDatabaseFailures verifies transactional storage faults never create a session identity.
func TestIdentityResolverPropagatesDatabaseFailures(t *testing.T) {
	for _, test := range []struct {
		name         string
		seedGroup    bool
		setup        []string
		want         error
		wantSQLState string
	}{
		{name: "lookup fails", seedGroup: true, wantSQLState: "42P01", setup: []string{`alter table external_identity rename to unavailable_identity`}},
		{name: "user group missing", want: pgx.ErrNoRows},
		{name: "identity insert fails", seedGroup: true, wantSQLState: "P0001", setup: []string{
			`create function fail_identity_insert() returns trigger language plpgsql as $$ begin raise exception 'identity storage unavailable'; end $$`,
			`create trigger fail_identity_insert before insert on external_identity for each row execute function fail_identity_insert()`,
		}},
		{name: "identity disappears after insert", seedGroup: true, want: pgx.ErrNoRows, setup: []string{
			`create function remove_identity_after_insert() returns trigger language plpgsql as $$ begin delete from external_identity where provider_id = new.provider_id and subject = new.subject; return new; end $$`,
			`create trigger remove_identity_after_insert after insert on external_identity for each row execute function remove_identity_after_insert()`,
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			pool := testdb.ProjectMigratedPool(t.Context(), t)
			if test.seedGroup {
				seedOIDCIdentityTestCatalog(t, pool)
			}
			provider := identityTestProvider(t, pool)
			for _, statement := range test.setup {
				if _, err := pool.Exec(t.Context(), statement); err != nil {
					t.Fatalf("prepare database fault: %v", err)
				}
			}
			_, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, IdentityClaims{
				Subject: "subject", Email: "person@example.com", EmailVerified: true,
			})
			if err == nil || (test.want != nil && !errors.Is(err, test.want)) {
				t.Fatalf("database failure = %v, want %v", err, test.want)
			}
			if test.wantSQLState != "" {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != test.wantSQLState {
					t.Fatalf("database failure = %v, want SQLSTATE %s", err, test.wantSQLState)
				}
			}
			var users int
			if err := pool.QueryRow(t.Context(), `select count(*) from app_user`).Scan(&users); err != nil || users != 0 {
				t.Fatalf("users after failed binding = %d, err=%v", users, err)
			}
		})
	}
}

// TestIdentityResolverPropagatesBoundIdentityUpdateFailure verifies a failed last-login write rolls back.
func TestIdentityResolverPropagatesBoundIdentityUpdateFailure(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	claims := IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true}
	resolver := NewDatabaseIdentityResolver(pool)
	if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); err != nil {
		t.Fatalf("bind identity: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `create function fail_identity_touch() returns trigger language plpgsql as $$ begin raise exception 'identity touch unavailable'; end $$`); err != nil {
		t.Fatalf("create update fault: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `create trigger fail_identity_touch before update on external_identity for each row execute function fail_identity_touch()`); err != nil {
		t.Fatalf("install update fault: %v", err)
	}
	if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); err == nil {
		t.Fatal("bound identity update failure was ignored")
	} else {
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "P0001" {
			t.Fatalf("bound identity update error = %v, want trigger failure", err)
		}
	}
}

// TestIdentityResolverPropagatesAdvisoryLockFailure verifies a canceled lock wait does not create a user.
func TestIdentityResolverPropagatesAdvisoryLockFailure(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	lock, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin advisory lock: %v", err)
	}
	defer func() { testdb.Rollback(t, lock.Rollback) }()
	lockKey := uuid.UUID(provider.ID.Bytes).String() + ":subject"
	if _, err := lock.Exec(t.Context(), `select pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		t.Fatalf("hold subject lock: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(ctx, provider, IdentityClaims{
			Subject: "subject", Email: "person@example.com", EmailVerified: true,
		})
		result <- err
	}()
	// Cancel only after PostgreSQL confirms the resolver reached this advisory lock.
	waitContext, stopWaiting := context.WithTimeout(t.Context(), 10*time.Second)
	defer stopWaiting()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := pool.QueryRow(waitContext, `select exists (
			select 1 from pg_locks where locktype = 'advisory' and not granted
			and $1::integer = any(pg_blocking_pids(pid))
		)`, int32(lock.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatalf("observe advisory lock wait: %v", err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("resolver returned before waiting for advisory lock: %v", err)
		case <-waitContext.Done():
			t.Fatal("resolver never waited for advisory lock")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("advisory lock wait error = %v, want canceled", err)
		}
	case <-waitContext.Done():
		t.Fatal("resolver did not return after cancellation")
	}
	var users int
	if err := pool.QueryRow(t.Context(), `select count(*) from app_user`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("users after failed lock = %d, err=%v", users, err)
	}
}

// TestFirstLoginAllowedRejectsMalformedAddresses verifies only exact verified mailbox domains are accepted.
func TestFirstLoginAllowedRejectsMalformedAddresses(t *testing.T) {
	if !firstLoginAllowed(IdentityClaims{Email: "person@EXAMPLE.com", EmailVerified: true}, []string{"example.com"}) {
		t.Fatal("valid normalized mailbox was rejected")
	}
	for _, email := range []string{"Person <person@example.com>", "person", "person@", "person@127.0.0.1"} {
		if firstLoginAllowed(IdentityClaims{Email: email, EmailVerified: true}, []string{"example.com"}) {
			t.Fatalf("malformed mailbox %q was accepted", email)
		}
	}
}

// TestExternalUsernamePreservesProviderNamespace verifies stable pseudonymous names and provider separation.
func TestExternalUsernamePreservesProviderNamespace(t *testing.T) {
	const subject = "stable-subject"
	got := externalUsername("company", subject)
	if got != externalUsername("company", subject) || !strings.HasPrefix(got, "oidc-company-") || len(got) != len("oidc-company-")+20 {
		t.Fatalf("unexpected stable username %q", got)
	}
	if strings.Contains(got, subject) || got == externalUsername("other", subject) || got == externalUsername("company", "another-subject") {
		t.Fatal("external username lost subject privacy or namespace separation")
	}
	for _, r := range strings.TrimPrefix(got, "oidc-company-") {
		if (r < 'a' || r > 'z') && (r < '2' || r > '7') {
			t.Fatalf("username suffix contains non-base32 character %q", r)
		}
	}
}

// TestExternalNicknameUsesSafeFallbacksAndRuneBounds verifies claim presentation never exceeds the user schema.
func TestExternalNicknameUsesSafeFallbacksAndRuneBounds(t *testing.T) {
	for _, test := range []struct {
		claims   IdentityClaims
		provider string
		want     string
	}{
		{claims: IdentityClaims{PreferredUsername: " preferred  name "}, provider: "Company", want: "preferred name"},
		{claims: IdentityClaims{Email: "local@example.com"}, provider: "Company", want: "local"},
		{claims: IdentityClaims{}, provider: "Company", want: "Company user"},
		{claims: IdentityClaims{}, provider: "", want: "user"},
		{claims: IdentityClaims{Name: strings.Repeat("界", 65)}, provider: "Company", want: strings.Repeat("界", 64)},
	} {
		if got := externalNickname(test.provider, test.claims); got != test.want {
			t.Fatalf("nickname = %q, want %q", got, test.want)
		}
	}
	if emailLocalPart("not-an-email") != "" || truncateRunes("short", 10) != "short" {
		t.Fatal("identity helper fallback changed")
	}
}

// TestIdentityResolverRejectsNilPool verifies unavailable storage fails closed.
func TestIdentityResolverRejectsNilPool(t *testing.T) {
	if _, err := NewDatabaseIdentityResolver(nil).ResolveOrCreate(t.Context(), RuntimeProvider{ID: pgtype.UUID{Valid: true}}, IdentityClaims{Subject: "subject"}); !errors.Is(err, ErrIdentityNotAllowed) {
		t.Fatalf("nil pool error = %v", err)
	}
}

func TestValidIdentityResolverInput(t *testing.T) {
	validProvider := RuntimeProvider{ID: pgtype.UUID{Valid: true}}
	resolver := &DatabaseIdentityResolver{}
	for _, test := range []struct {
		name     string
		provider RuntimeProvider
		claims   IdentityClaims
		want     bool
	}{
		{name: "valid subject", provider: validProvider, claims: IdentityClaims{Subject: "subject"}, want: true},
		{name: "invalid provider ID", provider: RuntimeProvider{}, claims: IdentityClaims{Subject: "subject"}},
		{name: "empty subject", provider: validProvider, claims: IdentityClaims{}},
		{name: "oversized subject", provider: validProvider, claims: IdentityClaims{Subject: strings.Repeat("s", maxExternalSubjectBytes+1)}},
		{name: "invalid UTF-8 subject", provider: validProvider, claims: IdentityClaims{Subject: string([]byte{0xff})}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validIdentityResolverInput(test.provider, test.claims); got != test.want {
				t.Fatalf("validIdentityResolverInput() = %t, want %t", got, test.want)
			}
			if !test.want {
				if _, err := resolver.resolveIn(t.Context(), nil, test.provider, test.claims); !errors.Is(err, ErrIdentityNotAllowed) {
					t.Fatalf("resolveIn() error = %v, want ErrIdentityNotAllowed", err)
				}
			}
		})
	}
}

// seedOIDCIdentityTestCatalog creates the built-in group required by provisioning tests.
func seedOIDCIdentityTestCatalog(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `insert into user_group (id, key, name, permissions, builtin, created_at, updated_at) values ($1, 'user', 'User', '["short_link:create"]', true, now(), now())`, uuid.New())
	if err != nil {
		t.Fatalf("seed user group: %v", err)
	}
}

// identityTestProvider persists and returns one enabled provider fixture.
func identityTestProvider(t *testing.T, pool *pgxpool.Pool) RuntimeProvider {
	t.Helper()
	id := uuid.New()
	_, err := pool.Exec(t.Context(), `insert into oidc_provider (id, key, display_name, issuer_url, client_id, client_secret_ciphertext, authorization_endpoint, token_endpoint, jwks_uri, allowed_email_domains, enabled, created_at, updated_at) values ($1, 'company', 'Company', 'https://id.example.com', 'client', '\x01', 'https://id.example.com/auth', 'https://id.example.com/token', 'https://id.example.com/jwks', '["example.com"]', true, now(), now())`, id)
	if err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	var updatedAt pgtype.Timestamptz
	if err := pool.QueryRow(t.Context(), `select updated_at from oidc_provider where id = $1`, id).Scan(&updatedAt); err != nil {
		t.Fatalf("read provider version: %v", err)
	}
	return RuntimeProvider{ID: uuidToPGUUID(id), Key: "company", DisplayName: "Company", IssuerURL: "https://id.example.com", ClientID: "client", AllowedEmailDomains: []string{"example.com"}, GroupMapping: GroupMappingConfig{Mappings: []GroupMappingRule{}}, UpdatedAt: updatedAt}
}
