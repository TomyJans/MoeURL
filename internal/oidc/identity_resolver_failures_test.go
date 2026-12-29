package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestIdentityResolverCoverageRejectsProviderMappingSnapshot(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	bad, err := json.Marshal(GroupMappingConfig{Enabled: true, ClaimName: "", Mappings: []GroupMappingRule{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `update oidc_provider set group_mapping = $2 where id = $1`, provider.ID, bad); err != nil {
		t.Fatal(err)
	}
	_, err = NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true})
	if !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("mapping snapshot error = %v", err)
	}
	var users int
	if err := pool.QueryRow(t.Context(), `select count(*) from app_user`).Scan(&users); err != nil {
		t.Fatal(err)
	}
	if users != 0 {
		t.Fatalf("users after rejected mapping = %d", users)
	}
}

func TestIdentityResolverCoverageRejectsInvalidGroupClaimsAndRollsBack(t *testing.T) {
	cases := []struct {
		name   string
		groups []string
	}{
		{"empty", []string{}},
		{"too many", makeStrings(maxOIDCClaimGroups+1, "group")},
		{"empty value", []string{""}},
		{"invalid utf8", []string{string([]byte{0xff})}},
		{"too long", []string{strings.Repeat("x", maxOIDCExternalGroupRunes+1)}},
		{"control", []string{"staff\n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.ProjectMigratedPool(t.Context(), t)
			seedOIDCIdentityTestCatalog(t, pool)
			provider := identityTestProvider(t, pool)
			provider.GroupMapping = GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{}}
			encoded, _ := json.Marshal(provider.GroupMapping)
			if err := pool.QueryRow(t.Context(), `update oidc_provider set group_mapping = $2 where id = $1 returning updated_at`, provider.ID, encoded).Scan(&provider.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			_, err := NewDatabaseIdentityResolver(pool).ResolveOrCreate(t.Context(), provider, IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true, Groups: tc.groups})
			if !errors.Is(err, ErrLoginFailed) {
				t.Fatalf("group claim error = %v", err)
			}
			var users, identities int
			if err := pool.QueryRow(t.Context(), `select count(*) from app_user`).Scan(&users); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(t.Context(), `select count(*) from external_identity`).Scan(&identities); err != nil {
				t.Fatal(err)
			}
			if users != 0 || identities != 0 {
				t.Fatalf("failed first login left users=%d identities=%d", users, identities)
			}
		})
	}
}

func TestIdentityResolverCoverageRejectsInvalidExistingGroupClaims(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	provider.GroupMapping = GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{}}
	encoded, _ := json.Marshal(provider.GroupMapping)
	if err := pool.QueryRow(t.Context(), `update oidc_provider set group_mapping = $2 where id = $1 returning updated_at`, provider.ID, encoded).Scan(&provider.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	claims := IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true, Groups: []string{"ok"}}
	resolver := NewDatabaseIdentityResolver(pool)
	if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); err != nil {
		t.Fatal(err)
	}
	var before time.Time
	if err := pool.QueryRow(t.Context(), `select last_login_at from external_identity where provider_id = $1 and subject = $2`, provider.ID, claims.Subject).Scan(&before); err != nil {
		t.Fatal(err)
	}
	claims.Groups = []string{"bad\x00group"}
	if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("existing invalid groups error = %v", err)
	}
	var after time.Time
	if err := pool.QueryRow(t.Context(), `select last_login_at from external_identity where provider_id = $1 and subject = $2`, provider.ID, claims.Subject).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !after.Equal(before) {
		t.Fatalf("last login changed after rollback: before=%v after=%v", before, after)
	}
}

func TestIdentityResolverCoveragePropagatesGroupMappingDatabaseFaults(t *testing.T) {
	cases := []struct{ name, setup, wantState string }{
		{"delete trigger", `create function fail_oidc_membership_delete() returns trigger language plpgsql as $$ begin raise exception 'delete unavailable'; end $$; create trigger fail_oidc_membership_delete before delete on oidc_identity_group_membership for each row execute function fail_oidc_membership_delete()`, "P0001"},
		{"insert trigger", `create function fail_oidc_membership_insert() returns trigger language plpgsql as $$ begin raise exception 'insert unavailable'; end $$; create trigger fail_oidc_membership_insert before insert on oidc_identity_group_membership for each row execute function fail_oidc_membership_insert()`, "P0001"},
		{"zero insert rows", `create function suppress_oidc_membership_insert() returns trigger language plpgsql as $$ begin return null; end $$; create trigger suppress_oidc_membership_insert before insert on oidc_identity_group_membership for each row execute function suppress_oidc_membership_insert()`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.ProjectMigratedPool(t.Context(), t)
			seedOIDCIdentityTestCatalog(t, pool)
			provider := identityTestProvider(t, pool)
			groupID, groupKey := uuid.New(), uuid.New().String()
			if _, err := pool.Exec(t.Context(), `insert into user_group (id,key,name,permissions,builtin,created_at,updated_at) values ($1,$2,'Staff','[]',false,now(),now())`, groupID, groupKey); err != nil {
				t.Fatal(err)
			}
			provider.GroupMapping = GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: "staff", GroupKey: groupKey}}}
			encoded, _ := json.Marshal(provider.GroupMapping)
			if err := pool.QueryRow(t.Context(), `update oidc_provider set group_mapping = $2 where id = $1 returning updated_at`, provider.ID, encoded).Scan(&provider.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			resolver := NewDatabaseIdentityResolver(pool)
			claims := IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true, Groups: []string{"staff"}}
			if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), tc.setup); err != nil {
				t.Fatal(err)
			}
			_, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
			if tc.wantState == "" {
				if !errors.Is(err, ErrLoginFailed) {
					t.Fatalf("zero-row insert error = %v", err)
				}
			} else {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != tc.wantState {
					t.Fatalf("fault error = %v, want %s", err, tc.wantState)
				}
			}
		})
	}
}

// TestSyncOIDCGroupMembershipsPropagatesTargetValidationQueryFailure reaches the
// validation query directly so the identity lookup cannot hide its error path.
func TestSyncOIDCGroupMembershipsPropagatesTargetValidationQueryFailure(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testdb.Rollback(t, tx.Rollback) }()
	if _, err := tx.Exec(t.Context(), `alter table user_group rename to unavailable_user_group`); err != nil {
		t.Fatal(err)
	}
	provider := RuntimeProvider{GroupMapping: GroupMappingConfig{
		Enabled: true, ClaimName: "groups",
		Mappings: []GroupMappingRule{{ExternalValue: "staff", GroupKey: uuid.NewString()}},
	}}
	err = syncOIDCGroupMemberships(t.Context(), sqlc.New(tx), provider, IdentityClaims{Groups: []string{"staff"}})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42P01" {
		t.Fatalf("target validation error = %v, want SQLSTATE 42P01", err)
	}
}

// TestIdentityResolverRejectsInvalidatedMappingTargets preserves the previous
// identity snapshot when any configured target stops being an eligible group.
func TestIdentityResolverRejectsInvalidatedMappingTargets(t *testing.T) {
	for _, tc := range []struct{ name, invalidate string }{
		{"missing target key", `update user_group set key = '123e4567-e89b-12d3-a456-426614174000' where not builtin`},
		{"builtin target", `update user_group set builtin = true where not builtin`},
		{"invalid permissions", `update user_group set permissions = '{}' where not builtin`},
		{"protected permissions", `update user_group set permissions = '["admin:access"]' where not builtin`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testdb.ProjectMigratedPool(t.Context(), t)
			seedOIDCIdentityTestCatalog(t, pool)
			provider := identityTestProvider(t, pool)
			groupID, groupKey := uuid.New(), uuid.NewString()
			if _, err := pool.Exec(t.Context(), `insert into user_group (id,key,name,permissions,builtin,created_at,updated_at) values ($1,$2,'Staff','[]',false,now(),now())`, groupID, groupKey); err != nil {
				t.Fatal(err)
			}
			provider.GroupMapping = GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: "staff", GroupKey: groupKey}}}
			encoded, err := json.Marshal(provider.GroupMapping)
			if err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(t.Context(), `update oidc_provider set group_mapping = $2 where id = $1 returning updated_at`, provider.ID, encoded).Scan(&provider.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			resolver := NewDatabaseIdentityResolver(pool)
			claims := IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true, Groups: []string{"staff"}}
			if _, err := resolver.ResolveOrCreate(t.Context(), provider, claims); err != nil {
				t.Fatal(err)
			}
			var before time.Time
			if err := pool.QueryRow(t.Context(), `select last_login_at from external_identity where provider_id = $1 and subject = $2`, provider.ID, claims.Subject).Scan(&before); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), tc.invalidate); err != nil {
				t.Fatal(err)
			}
			// An unknown claim would clear this source if target validation were bypassed.
			claims.Groups = []string{"unknown"}
			got, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
			if !errors.Is(err, ErrLoginFailed) || got.ID != "" {
				t.Fatalf("invalid target login = %#v, %v, want ErrLoginFailed without user", got, err)
			}
			var after time.Time
			if err := pool.QueryRow(t.Context(), `select last_login_at from external_identity where provider_id = $1 and subject = $2`, provider.ID, claims.Subject).Scan(&after); err != nil {
				t.Fatal(err)
			}
			var memberships int
			if err := pool.QueryRow(t.Context(), `select count(*) from oidc_identity_group_membership where provider_id = $1 and subject = $2 and user_group_id = $3`, provider.ID, claims.Subject, groupID).Scan(&memberships); err != nil {
				t.Fatal(err)
			}
			if memberships != 1 || !after.Equal(before) {
				t.Fatalf("invalid target changed identity snapshot: memberships=%d, before=%v, after=%v", memberships, before, after)
			}
		})
	}
}

func TestIdentityResolverCoverageCancelsUserRowLock(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	resolver := NewDatabaseIdentityResolver(pool)
	claims := IdentityClaims{Subject: "subject", Email: "person@example.com", EmailVerified: true}
	user, err := resolver.ResolveOrCreate(t.Context(), provider, claims)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testdb.Rollback(t, holder.Rollback) }()
	if _, err := holder.Exec(t.Context(), `select id from app_user where id = $1 for share`, user.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := resolver.ResolveOrCreate(ctx, provider, claims); done <- e }()
	waitCtx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		err := pool.QueryRow(waitCtx, `select exists (select 1 from pg_stat_activity where wait_event_type = 'Lock' and query like '%select id from app_user where id = $1 for update%')`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case e := <-done:
			t.Fatalf("resolver returned before row lock: %v", e)
		case <-waitCtx.Done():
			t.Fatal("resolver never waited for app_user lock")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("row lock error = %v", err)
		}
	case <-waitCtx.Done():
		t.Fatal("resolver did not cancel")
	}
}

func makeStrings(n int, value string) []string {
	result := make([]string, n)
	for i := range result {
		result[i] = value
	}
	return result
}
