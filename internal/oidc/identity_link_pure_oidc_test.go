package oidc

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// Omission is the sole password-free transport shape, while explicit empty input remains invalid.
func TestIdentityLinkStartWithoutPassword(t *testing.T) {
	value, err := decodeIdentityLinkStart(httptest.NewRecorder(), linkRequest(t, "POST", "/", `{}`))
	require.NoError(t, err)
	require.Empty(t, value)
}

// newPureIdentityLinkFixture preserves an existing identity on another provider.
func newPureIdentityLinkFixture(t *testing.T) *identityLinkFixture {
	t.Helper()
	f := newIdentityLinkFixture(t)
	_, err := f.pool.Exec(t.Context(), `update app_user set password_hash=null where id=$1;`, f.userID)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into oidc_provider(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at) select gen_random_uuid(),'existing','Existing',issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,false,clock_timestamp(),clock_timestamp() from oidc_provider where key='company'`)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at) select id,'existing-subject',$1,clock_timestamp(),clock_timestamp() from oidc_provider where key='existing'`, f.userID)
	require.NoError(t, err)
	return f
}

// Callback must retain the original proof type and recheck every authoritative condition.
func TestPureOIDCIdentityLinkCallbackRechecks(t *testing.T) {
	for _, tc := range []struct {
		name, statement string
		want            error
	}{
		{"window elapsed", `update session set created_at=clock_timestamp()-interval '5 minutes'`, ErrOIDCReauthenticationRequired},
		{"future creation", `update session set created_at=clock_timestamp()+interval '1 minute'`, ErrOIDCReauthenticationRequired},
		{"existing identity removed", `delete from external_identity`, ErrOIDCReauthenticationRequired},
		{"local credential added", `update app_user set password_hash='unsupported'`, ErrOIDCReauthenticationRequired},
		{"session revoked", `update session set revoked_at=clock_timestamp()`, auth.ErrInvalidSession},
		{"session expired", `update session set expires_at=clock_timestamp()-interval '1 second'`, auth.ErrInvalidSession},
		{"account disabled", `update app_user set status='disabled'`, auth.ErrInvalidSession},
		{"provider changed", `update oidc_provider set updated_at=clock_timestamp()`, ErrLoginFailed},
		{"audit failure", `create function fail_pure_link_audit() returns trigger language plpgsql as $$ begin raise exception 'audit unavailable'; end $$; create trigger fail_pure_link_audit before insert on audit_log for each row execute function fail_pure_link_audit()`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPureIdentityLinkFixture(t)
			start := f.start(t)
			f.service.protocol = &linkProtocolHook{base: f.protocol, hook: func() {
				_, err := f.pool.Exec(t.Context(), tc.statement)
				require.NoError(t, err)
			}}
			err := f.callback(t, start)
			require.Error(t, err)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			}
			var count int
			require.NoError(t, f.pool.QueryRow(t.Context(), `select count(*) from external_identity e join oidc_provider p on p.id=e.provider_id where p.key='company'`).Scan(&count))
			require.Zero(t, count)
			require.Zero(t, f.count(t, "audit_log"))
			require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
		})
	}
}

// A non-null unsupported hash must never obtain the password-free proof path.
func TestPureOIDCIdentityLinkRejectsUnsupportedCredential(t *testing.T) {
	f := newPureIdentityLinkFixture(t)
	_, err := f.pool.Exec(t.Context(), `update app_user set password_hash='unsupported'`)
	require.NoError(t, err)
	list, err := f.service.List(t.Context(), f.sessionID, f.userID)
	require.NoError(t, err)
	require.False(t, list.CanLink)
	require.False(t, list.RequiresPassword)
	_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
	require.ErrorIs(t, err, auth.ErrPasswordUnavailable)
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
}

// Revocation wins if it holds the exact session row before callback obtains that lock.
func TestPureOIDCIdentityLinkLocksExactSession(t *testing.T) {
	f := newPureIdentityLinkFixture(t)
	start := f.start(t)
	holder, err := f.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Rollback(context.Background()) })
	_, err = holder.Exec(t.Context(), `select id from session where id=$1 for update`, f.sessionID)
	require.NoError(t, err)
	result := make(chan error, 1)
	go func() { result <- f.callback(t, start) }()
	waitIdentityLinkLock(t, f, "GetPasswordSessionForUpdate")
	_, err = holder.Exec(t.Context(), `update session set revoked_at=clock_timestamp() where id=$1`, f.sessionID)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))
	require.ErrorIs(t, <-result, auth.ErrInvalidSession)
	require.Equal(t, 1, f.count(t, "external_identity"))
	require.Zero(t, f.count(t, "audit_log"))
}

// Start must recheck the original proof after upstream configuration reads and before insertion.
func TestPureOIDCIdentityLinkStartRechecks(t *testing.T) {
	for _, mutation := range []string{
		`update session set created_at=clock_timestamp()-interval '5 minutes'`,
		`update app_user set password_hash='unsupported'`,
	} {
		f := newPureIdentityLinkFixture(t)
		var got error
		runLinkStartProviderChange(t, f, mutation, func() {
			_, got = f.service.Start(t.Context(), f.sessionID, f.userID, "company", "")
		})
		require.ErrorIs(t, got, ErrOIDCReauthenticationRequired)
		require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
	}
}

// Fault injection keeps the exact database boundary observable without masking infrastructure errors.
func TestPureOIDCIdentityLinkReauthenticationReadErrors(t *testing.T) {
	for _, stage := range []string{"list", "start", "start locked", "callback"} {
		for _, fault := range []error{errors.New("database unavailable"), pgx.ErrNoRows} {
			t.Run(stage+fault.Error(), func(t *testing.T) {
				f := newPureIdentityLinkFixture(t)
				var start IdentityLinkStart
				if stage == "callback" {
					start = f.start(t)
				}
				database := &linkFaultDB{identityLinkDatabase: f.pool, pattern: "GetOIDCIdentityLinkReauthenticationState", err: fault}
				if stage == "start locked" {
					database.remaining = 1
				}
				f.service.database = database
				var err error
				switch stage {
				case "list":
					_, err = f.service.List(t.Context(), f.sessionID, f.userID)
				case "callback":
					err = f.callback(t, start)
				default:
					_, err = f.service.Start(t.Context(), f.sessionID, f.userID, "company", "")
				}
				if errors.Is(fault, pgx.ErrNoRows) && (stage == "list" || stage == "start") {
					require.ErrorIs(t, err, auth.ErrInvalidSession)
				} else {
					require.ErrorIs(t, err, fault)
				}
				require.Equal(t, 1, f.count(t, "external_identity"))
				require.Zero(t, f.count(t, "audit_log"))
			})
		}
	}
}
