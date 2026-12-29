package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestVerifyCurrentPasswordPreservesRawInput catches normalization, escaping, and rejection of legacy password lengths.
func TestVerifyCurrentPasswordPreservesRawInput(t *testing.T) {
	pool, service, _ := passwordFixture(t)
	for _, tt := range []struct {
		name, session, password, wantID string
		want                            error
	}{
		{"original", "current", " old <&密码> ", "00000000-0000-0000-0000-000000000101", nil},
		{"other owner", "other-user", " old <&密码> ", "00000000-0000-0000-0000-000000000102", nil},
		{"trimmed", "current", "old <&密码>", "", ErrInvalidCredentials},
		{"escaped", "current", " old &lt;&amp;密码&gt; ", "", ErrInvalidCredentials},
	} {
		t.Run(tt.name, func(t *testing.T) {
			id, err := service.VerifyCurrentPassword(t.Context(), tt.session, tt.password)
			if !errors.Is(err, tt.want) || id != tt.wantID {
				t.Fatalf("proof id=%q error=%v", id, err)
			}
		})
	}
	for _, raw := range []string{" ", "x", strings.Repeat("界", 1365) + "a"} {
		hash, err := HashPassword(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `update app_user set password_hash=$1 where username='alice'`, hash); err != nil {
			t.Fatal(err)
		}
		id, err := service.VerifyCurrentPassword(t.Context(), "current", raw)
		if err != nil || id != "00000000-0000-0000-0000-000000000101" {
			t.Fatalf("legacy password bytes=%d id=%q error=%v", len(raw), id, err)
		}
	}
}

// TestVerifyCurrentPasswordValidatesInput catches malformed UTF-8, byte-limit errors, and missing sessions before database work.
func TestVerifyCurrentPasswordValidatesInput(t *testing.T) {
	service := NewService(nil, time.Hour)
	for _, raw := range []string{"", "\xff", strings.Repeat("a", 4097), strings.Repeat("界", 1366)} {
		id, err := service.VerifyCurrentPassword(t.Context(), "current", raw)
		if !errors.Is(err, ErrInvalidPasswordInput) || id != "" {
			t.Fatalf("invalid input id=%q error=%v", id, err)
		}
	}
	for _, raw := range []string{" ", "x", strings.Repeat("a", 4096)} {
		id, err := service.VerifyCurrentPassword(t.Context(), "", raw)
		if !errors.Is(err, ErrInvalidSession) || id != "" {
			t.Fatalf("missing session id=%q error=%v", id, err)
		}
	}
}

// TestVerifyCurrentPasswordSharesFailureWindow catches independent proof budgets and off-by-one blocking across all three entry points.
func TestVerifyCurrentPasswordSharesFailureWindow(t *testing.T) {
	pool, service, _ := passwordFixture(t)
	for i := int16(0); i < LoginFailureThreshold-1; i++ {
		var err error
		if i%2 == 0 {
			_, err = service.Login(t.Context(), LoginInput{Username: "alice", Password: "wrong"})
		} else {
			err = service.ChangePassword(t.Context(), "current", ChangePasswordInput{CurrentPassword: "wrong", NewPassword: "new-password"})
		}
		if !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("pre-threshold attempt %d error=%v", i+1, err)
		}
	}
	if id, err := service.VerifyCurrentPassword(t.Context(), "current", "wrong"); !errors.Is(err, ErrLoginRateLimited) || id != "" {
		t.Fatalf("threshold proof id=%q error=%v", id, err)
	}
	var failures int16
	var blocked bool
	if err := pool.QueryRow(t.Context(), `select failed_attempts, blocked_until>clock_timestamp() from auth_login_attempt where username_hash=$1`, hashLoginUsername("alice")).Scan(&failures, &blocked); err != nil {
		t.Fatal(err)
	}
	if failures != LoginFailureThreshold || !blocked {
		t.Fatalf("shared failures=%d blocked=%t", failures, blocked)
	}
	if _, err := service.Login(t.Context(), LoginInput{Username: "alice", Password: " old <&密码> "}); !errors.Is(err, ErrLoginRateLimited) {
		t.Fatalf("blocked login error=%v", err)
	}
	if err := service.ChangePassword(t.Context(), "current", ChangePasswordInput{CurrentPassword: " old <&密码> ", NewPassword: "new-password"}); !errors.Is(err, ErrLoginRateLimited) {
		t.Fatalf("blocked change error=%v", err)
	}
	if id, err := service.VerifyCurrentPassword(t.Context(), "current", " old <&密码> "); !errors.Is(err, ErrLoginRateLimited) || id != "" {
		t.Fatalf("blocked proof id=%q error=%v", id, err)
	}
	if _, err := pool.Exec(t.Context(), `update auth_login_attempt set blocked_until=clock_timestamp()-interval '1 second',window_started_at=clock_timestamp()-interval '16 minutes'`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.VerifyCurrentPassword(t.Context(), "current", " old <&密码> "); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := pool.QueryRow(t.Context(), `select count(*) from auth_login_attempt`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("successful proof remaining failures=%d error=%v", remaining, err)
	}
}

// TestVerifyCurrentPasswordNoCredentialOrSessionMutation catches password, user, audit, or session writes during either outcome.
func TestVerifyCurrentPasswordNoCredentialOrSessionMutation(t *testing.T) {
	pool, service, _ := passwordFixture(t)
	before := passwordProofPersistentState(t, pool)
	service.loginPolicy = internalLoginPolicyFunc(func(context.Context) (bool, error) {
		t.Error("proof consulted local-login admission policy")
		return false, nil
	})
	for _, raw := range []string{"wrong", " old <&密码> "} {
		_, err := service.VerifyCurrentPassword(t.Context(), "current", raw)
		if raw == "wrong" && !errors.Is(err, ErrInvalidCredentials) || raw != "wrong" && err != nil {
			t.Fatalf("proof error=%v", err)
		}
		if after := passwordProofPersistentState(t, pool); after != before {
			t.Fatal("proof changed account, session, or audit state")
		}
	}
}

// passwordProofPersistentState captures complete rows so unnoticed timestamps, revocations, and new sessions are observable.
func passwordProofPersistentState(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var state string
	if err := pool.QueryRow(t.Context(), `select jsonb_build_object(
		'users',(select jsonb_agg(to_jsonb(u) order by u.id) from app_user u),
		'sessions',(select jsonb_agg(to_jsonb(s) order by s.id) from session s),
		'audit',(select jsonb_agg(to_jsonb(a) order by a.id) from audit_log a))::text`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

// TestVerifyCurrentPasswordSupportsInitialAdmin catches confusion between builtin user groups and the initial non-builtin administrator account.
func TestVerifyCurrentPasswordSupportsInitialAdmin(t *testing.T) {
	pool, service, _ := passwordFixture(t)
	// Initialization creates a builtin admin group and an app_user with builtin=false.
	if _, err := pool.Exec(t.Context(), `update user_group set key='admin',name='Admin' where key='user'; update app_user set username='admin' where username='alice'`); err != nil {
		t.Fatal(err)
	}
	id, err := service.VerifyCurrentPassword(t.Context(), "current", " old <&密码> ")
	if err != nil || id != "00000000-0000-0000-0000-000000000101" {
		t.Fatalf("initial admin proof id=%q error=%v", id, err)
	}
}

// TestVerifyCurrentPasswordRejectsIneligibleIdentity catches account restrictions in both the initial lookup and locked recheck.
func TestVerifyCurrentPasswordRejectsIneligibleIdentity(t *testing.T) {
	for _, afterLookup := range []bool{false, true} {
		phase := "initial"
		if afterLookup {
			phase = "after lookup"
		}
		for _, tt := range []struct {
			name, mutation string
			want           error
		}{
			{"missing session", `delete from session where id='current'`, ErrInvalidSession},
			{"expired", `update session set expires_at=clock_timestamp() where id='current'`, ErrInvalidSession},
			{"revoked", `update session set revoked_at=clock_timestamp() where id='current'`, ErrInvalidSession},
			{"disabled", `update app_user set status='disabled' where username='alice'`, ErrInvalidSession},
			{"deleted", `update app_user set deleted_at=clock_timestamp() where username='alice'`, ErrInvalidSession},
			{"builtin", `update app_user set builtin=true where username='alice'`, ErrInvalidSession},
			{"guest", `update app_user set group_id='00000000-0000-0000-0000-000000000002' where username='alice'`, ErrInvalidSession},
			{"oidc only", `update app_user set password_hash=null where username='alice'`, ErrPasswordUnavailable},
			{"unsupported hash", `update app_user set password_hash='unsupported' where username='alice'`, ErrPasswordUnavailable},
		} {
			t.Run(phase+"/"+tt.name, func(t *testing.T) {
				pool, service, _ := passwordFixture(t)
				mutate := func() {
					if _, err := pool.Exec(t.Context(), tt.mutation); err != nil {
						t.Fatal(err)
					}
				}
				if afterLookup {
					var once sync.Once
					service = passwordTracedService(t, pool, passwordQueryTracer{end: func(query string) {
						if strings.Contains(query, "GetPasswordAccountBySession") {
							once.Do(mutate)
						}
					}})
				} else {
					mutate()
				}
				service.verifyPassword = func(string, string) bool { t.Error("ineligible identity reached verifier"); return true }
				id, err := service.VerifyCurrentPassword(t.Context(), "current", " old <&密码> ")
				if !errors.Is(err, tt.want) || id != "" {
					t.Fatalf("ineligible proof id=%q error=%v", id, err)
				}
			})
		}
	}
}

// TestVerifyCurrentPasswordSessionRecheckedAfterUserLock catches revocations, expiry, and reassignment committed by the user-lock owner.
func TestVerifyCurrentPasswordSessionRecheckedAfterUserLock(t *testing.T) {
	for _, mutation := range []string{
		`update session set revoked_at=clock_timestamp() where id='current'`,
		`update session set expires_at=clock_timestamp() where id='current'`,
		`update session set user_id='00000000-0000-0000-0000-000000000102' where id='current'`,
	} {
		t.Run(mutation, func(t *testing.T) {
			pool, service, _ := passwordFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			if _, err := tx.Exec(ctx, `select id from app_user where username='alice' for update`); err != nil {
				t.Fatal(err)
			}
			service.verifyPassword = func(string, string) bool { t.Error("stale session reached verifier"); return true }
			result := make(chan error, 1)
			go func() {
				id, err := service.VerifyCurrentPassword(ctx, "current", " old <&密码> ")
				if id != "" {
					result <- errors.New("stale session returned an identity")
					return
				}
				result <- err
			}()
			waitForPasswordLock(t, ctx, pool)
			if _, err := tx.Exec(ctx, mutation); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := waitForInternalAuthValue(t, ctx, result, "proof after user lock"); !errors.Is(err, ErrInvalidSession) {
				t.Fatalf("stale proof error=%v", err)
			}
		})
	}
}

// TestVerifyCurrentPasswordSharesAdmission catches creation of independent operation or Argon2 capacity for proofs.
func TestVerifyCurrentPasswordSharesAdmission(t *testing.T) {
	for _, operationSlots := range []bool{true, false} {
		name := "argon slots"
		if operationSlots {
			name = "operation slots"
		}
		t.Run(name, func(t *testing.T) {
			pool, service, _ := passwordFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			slots := service.passwordVerificationSlots
			if operationSlots {
				slots = service.loginSlots
			}
			for range cap(slots) - 1 {
				slots <- struct{}{}
			}
			defer func() {
				for range cap(slots) - 1 {
					<-slots
				}
			}()
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			service.verifyPassword = func(raw, hash string) bool {
				close(entered)
				<-release
				return VerifyPassword(raw, hash)
			}
			result := make(chan error, 1)
			go func() { _, err := service.VerifyCurrentPassword(ctx, "current", " old <&密码> "); result <- err }()
			waitForInternalAuthSignal(t, ctx, entered, "proof holding shared capacity")
			if _, err := service.Login(ctx, LoginInput{Username: "bob", Password: " old <&密码> "}); !errors.Is(err, ErrLoginRateLimited) {
				t.Fatalf("login bypassed capacity error=%v", err)
			}
			if err := service.ChangePassword(ctx, "other-user", ChangePasswordInput{CurrentPassword: " old <&密码> ", NewPassword: "new-password"}); !errors.Is(err, ErrLoginRateLimited) {
				t.Fatalf("change bypassed capacity error=%v", err)
			}
			if _, err := service.VerifyCurrentPassword(ctx, "other-user", " old <&密码> "); !errors.Is(err, ErrLoginRateLimited) {
				t.Fatalf("proof bypassed capacity error=%v", err)
			}
			unblock()
			if err := waitForInternalAuthValue(t, ctx, result, "admitted proof"); err != nil {
				t.Fatal(err)
			}
			var attempts int
			if err := pool.QueryRow(ctx, `select count(*) from auth_login_attempt`).Scan(&attempts); err != nil || attempts != 0 {
				t.Fatalf("rejected admission changed attempts=%d error=%v", attempts, err)
			}
		})
	}
}

// TestVerifyCurrentPasswordCancellationCommitsFailure catches request cancellation being used to roll back a wrong-password attempt.
func TestVerifyCurrentPasswordCancellationCommitsFailure(t *testing.T) {
	pool, service, _ := passwordFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	service.verifyPassword = func(raw, hash string) bool { cancel(); return VerifyPassword(raw, hash) }
	if id, err := service.VerifyCurrentPassword(ctx, "current", "wrong"); !errors.Is(err, ErrInvalidCredentials) || id != "" {
		t.Fatalf("canceled proof id=%q error=%v", id, err)
	}
	var failures int
	if err := pool.QueryRow(t.Context(), `select failed_attempts from auth_login_attempt where username_hash=$1`, hashLoginUsername("alice")).Scan(&failures); err != nil || failures != 1 {
		t.Fatalf("canceled failure count=%d error=%v", failures, err)
	}
}

// TestVerifyCurrentPasswordInfrastructureRollback catches swallowed query failures, leaked identities, and partially committed failure state.
func TestVerifyCurrentPasswordInfrastructureRollback(t *testing.T) {
	for _, tt := range []struct {
		name, query string
		wrong, seed bool
	}{
		{"account lookup", "GetPasswordAccountBySession", false, true},
		{"begin", "begin", false, true},
		{"attempt lock", "GetAuthLoginAttemptForUpdate", false, true},
		{"attempt create", "EnsureAuthLoginAttempt", false, false},
		{"user lock", "GetPasswordAccountForUpdate", false, true},
		{"session lock", "GetPasswordSessionForUpdate", false, true},
		{"failure record", "RecordAuthLoginFailure", true, true},
		{"failure commit", "commit", true, true},
		{"attempt delete", "DeleteAuthLoginAttempt", false, true},
		{"success commit", "commit", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pool, _, _ := passwordFixture(t)
			if tt.seed {
				if _, err := pool.Exec(t.Context(), `insert into auth_login_attempt(username_hash,failed_attempts,window_started_at,updated_at) values($1,3,now(),now())`, hashLoginUsername("alice")); err != nil {
					t.Fatal(err)
				}
			}
			before := passwordProofPersistentState(t, pool)
			hit := false
			service := passwordTracedService(t, pool, passwordQueryTracer{start: func(ctx context.Context, query string) context.Context {
				if strings.Contains(query, tt.query) {
					hit = true
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					return canceled
				}
				return ctx
			}})
			raw := " old <&密码> "
			if tt.wrong {
				raw = "wrong"
			}
			id, err := service.VerifyCurrentPassword(t.Context(), "current", raw)
			if !hit || err == nil || id != "" || errors.Is(err, ErrInvalidCredentials) || errors.Is(err, ErrLoginRateLimited) || errors.Is(err, ErrInvalidSession) {
				t.Fatalf("fault hit=%t id=%q error=%v", hit, id, err)
			}
			if passwordProofPersistentState(t, pool) != before {
				t.Fatal("infrastructure failure changed persistent identity state")
			}
			var attempts int
			if err := pool.QueryRow(t.Context(), `select coalesce(sum(failed_attempts),0) from auth_login_attempt`).Scan(&attempts); err != nil {
				t.Fatal(err)
			}
			want := 0
			if tt.seed {
				want = 3
			}
			if attempts != want {
				t.Fatalf("partial failure state=%d want=%d", attempts, want)
			}
		})
	}
}

// TestVerifyCurrentPasswordOperationDeadline catches proof operations escaping the existing bounded, cancellation-independent context.
func TestVerifyCurrentPasswordOperationDeadline(t *testing.T) {
	pool, _, _ := passwordFixture(t)
	service := passwordTracedService(t, pool, passwordQueryTracer{start: func(ctx context.Context, query string) context.Context {
		if strings.Contains(query, "GetPasswordAccountBySession") {
			<-ctx.Done()
		}
		return ctx
	}})
	service.loginOperationTimeout = 20 * time.Millisecond
	id, err := service.VerifyCurrentPassword(t.Context(), "current", " old <&密码> ")
	if id != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("bounded proof id=%q error=%v", id, err)
	}
}

// Shared eligibility must reject malformed and unsupported stored hashes without changing login state.
func TestSupportsLocalPasswordCredentialShape(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{loginDummyPasswordHash, true},
		{"", false},
		{"$argon2id$v=19$m=1,t=1,p=4$Br1VkWYfZh4At1JIZgluRg$oo5ZbILTTrshpMQUQxgjSWh7sJJWbxt8i+KrE+Vu2sI", false},
		{"$argon2id$v=19$m=65536,t=1,p=4$bad$bad", false},
	} {
		if got := SupportsLocalPassword(tc.value); got != tc.want {
			t.Fatalf("local credential capability = %v, want %v", got, tc.want)
		}
	}
}
