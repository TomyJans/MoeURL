package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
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
		{"validation query", `alter table user_group rename to unavailable_user_group`, "42P01"},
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

func TestIdentityResolverCoverageConvertsValidIdentityRow(t *testing.T) {
	got, err := currentUserFromIdentityRow(sqlc.GetExternalIdentityUserRow{UserID: "user-id", Username: "user", Nickname: "Name", GroupKey: "group", Permissions: []byte(`['bad']`)})
	if err == nil || !reflect.DeepEqual(got, auth.CurrentUser{}) {
		t.Fatalf("invalid permissions unexpectedly succeeded: %#v %v", got, err)
	}
	got, err = currentUserFromIdentityRow(sqlc.GetExternalIdentityUserRow{UserID: "user-id", Username: "user", Nickname: "Name", GroupKey: "group", Permissions: []byte(`["short_link:create","statistics:read"]`)})
	if err != nil {
		t.Fatal(err)
	}
	want := auth.CurrentUser{ID: "user-id", Username: "user", Nickname: "Name", GroupKey: "group", Permissions: []string{"short_link:create", "statistics:read"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("current user = %#v, want %#v", got, want)
	}
}

func makeStrings(n int, value string) []string {
	result := make([]string, n)
	for i := range result {
		result[i] = value
	}
	return result
}
