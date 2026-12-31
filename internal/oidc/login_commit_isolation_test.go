package oidc

import (
	"errors"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/testdb"
)

// These cases require PostgreSQL and have not been run while the budget is blocked.
func TestOIDCLoginUnlinkPreservesOtherOwnerSession(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	sessions := auth.NewSessionService(pool, time.Hour)
	committer := NewDatabaseLoginCommitter(pool, sessions)
	firstClaims := IdentityClaims{Subject: "owner-one", Email: "one@example.com", EmailVerified: true}
	secondClaims := IdentityClaims{Subject: "owner-two", Email: "two@example.com", EmailVerified: true}
	first, err := committer.CommitLogin(t.Context(), provider, firstClaims)
	if err != nil {
		t.Fatal(err)
	}
	second, err := committer.CommitLogin(t.Context(), provider, secondClaims)
	if err != nil {
		t.Fatal(err)
	}
	if first.UserID == second.UserID {
		t.Fatal("distinct subjects unexpectedly share an owner")
	}
	simulateR1Unlink(t, pool, provider, firstClaims.Subject, first.UserID)
	if _, err := sessions.Resolve(t.Context(), first.ID); !errors.Is(err, auth.ErrInvalidSession) {
		t.Fatalf("unlinked owner session=%v", err)
	}
	if current, err := sessions.Resolve(t.Context(), second.ID); err != nil || current.UserID != second.UserID {
		t.Fatalf("other owner session=%#v err=%v", current, err)
	}
	again, err := committer.CommitLogin(t.Context(), provider, secondClaims)
	if err != nil || again.UserID != second.UserID {
		t.Fatalf("other owner login=%#v err=%v", again, err)
	}
	var bound string
	if err := pool.QueryRow(t.Context(), "select user_id::text from external_identity where provider_id=$1 and subject=$2", provider.ID, secondClaims.Subject).Scan(&bound); err != nil || bound != second.UserID {
		t.Fatalf("other owner binding=%s err=%v", bound, err)
	}
}

func TestOIDCLoginReboundIdentityABAUsesCurrentBinding(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	provider := identityTestProvider(t, pool)
	sessions := auth.NewSessionService(pool, time.Hour)
	committer := NewDatabaseLoginCommitter(pool, sessions)
	claims := IdentityClaims{Subject: "rebound-aba", Email: "user@example.com", EmailVerified: true}
	before, err := committer.CommitLogin(t.Context(), provider, claims)
	if err != nil {
		t.Fatal(err)
	}
	simulateR1Unlink(t, pool, provider, claims.Subject, before.UserID)
	// Explicitly recreate the same tuple. Equality with an old resolver snapshot
	// cannot establish whether the original binding survived the intervening unlink.
	if _, err := pool.Exec(t.Context(), "insert into external_identity (provider_id,subject,user_id,created_at,last_login_at) values ($1,$2,$3,clock_timestamp(),clock_timestamp())", provider.ID, claims.Subject, before.UserID); err != nil {
		t.Fatal(err)
	}
	after, err := committer.CommitLogin(t.Context(), provider, claims)
	if err != nil || after.UserID != before.UserID || after.ID == before.ID {
		t.Fatalf("fresh rebound login=%#v err=%v", after, err)
	}
	if _, err := sessions.Resolve(t.Context(), before.ID); !errors.Is(err, auth.ErrInvalidSession) {
		t.Fatalf("old session revived after ABA: %v", err)
	}
	if current, err := sessions.Resolve(t.Context(), after.ID); err != nil || current.UserID != before.UserID {
		t.Fatalf("fresh rebound session=%#v err=%v", current, err)
	}
}
