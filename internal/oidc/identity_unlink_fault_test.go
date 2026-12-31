package oidc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// unlinkFaultDatabase intercepts one selected operation while all other SQL and
// transaction cleanup still execute against the isolated PostgreSQL fixture.
type unlinkFaultDatabase struct {
	*pgxpool.Pool
	query                   string
	occurrence, seen        int
	fault                   error
	change                  func([]any)
	zeroDelete              bool
	beginError, commitError error
	rollback                bool
}

func (d *unlinkFaultDatabase) matches(query string) bool {
	if !strings.HasPrefix(query, d.query) || d.query == "" {
		return false
	}
	d.seen++
	return d.seen == d.occurrence
}

func (d *unlinkFaultDatabase) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if d.matches(query) {
		if d.fault != nil {
			return unlinkFaultRow{fault: d.fault}
		}
		return unlinkFaultRow{change: d.change, row: d.Pool.QueryRow(ctx, query, args...)}
	}
	return d.Pool.QueryRow(ctx, query, args...)
}

func (d *unlinkFaultDatabase) Begin(ctx context.Context) (pgx.Tx, error) {
	if d.beginError != nil {
		return nil, d.beginError
	}
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &unlinkFaultTx{Tx: tx, database: d}, nil
}

type unlinkFaultRow struct {
	row    pgx.Row
	fault  error
	change func([]any)
}

func (r unlinkFaultRow) Scan(dest ...any) error {
	if r.fault != nil {
		return r.fault
	}
	if err := r.row.Scan(dest...); err != nil {
		return err
	}
	if r.change != nil {
		r.change(dest)
	}
	return nil
}

type unlinkFaultTx struct {
	pgx.Tx
	database *unlinkFaultDatabase
}

func (tx *unlinkFaultTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if tx.database.matches(query) {
		if tx.database.fault != nil {
			return unlinkFaultRow{fault: tx.database.fault}
		}
		return unlinkFaultRow{change: tx.database.change, row: tx.Tx.QueryRow(ctx, query, args...)}
	}
	return tx.Tx.QueryRow(ctx, query, args...)
}
func (tx *unlinkFaultTx) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	if tx.database.matches(query) {
		return nil, tx.database.fault
	}
	return tx.Tx.Query(ctx, query, args...)
}
func (tx *unlinkFaultTx) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if tx.database.matches(query) {
		if tx.database.zeroDelete {
			return pgconn.NewCommandTag("DELETE 0"), nil
		}
		return pgconn.CommandTag{}, tx.database.fault
	}
	return tx.Tx.Exec(ctx, query, args...)
}
func (tx *unlinkFaultTx) Commit(ctx context.Context) error {
	if tx.database.commitError != nil {
		return tx.database.commitError
	}
	return tx.Tx.Commit(ctx)
}
func (tx *unlinkFaultTx) Rollback(ctx context.Context) error {
	tx.database.rollback = true
	return tx.Tx.Rollback(ctx)
}

type unlinkFaultPolicy struct{ err error }

func (p unlinkFaultPolicy) LockLocalLogin(context.Context, pgx.Tx) (bool, error) { return false, p.err }

func TestIdentityUnlinkDatabaseFaultsRollBack(t *testing.T) {
	fault := errors.New("injected unlink storage failure")
	for _, tc := range []struct {
		name, query string
		occurrence  int
		fault, want error
		change      func([]any)
	}{
		{"account read error", "GetPasswordAccountBySession", 1, fault, fault, nil},
		{"account owner mismatch", "GetPasswordAccountBySession", 1, nil, ErrPermissionDenied, func(dest []any) { *dest[0].(*string) = uuid.NewString() }},
		{"provider read error", "LockOIDCIdentityProviderForUnlink", 1, fault, fault, nil},
		{"binding read error", "GetOIDCIdentityForUnlink", 1, fault, fault, nil},
		{"identity lock error", "LockExternalIdentityKey", 1, fault, fault, nil},
		{"owner disappeared", "GetOIDCIdentityUnlinkAccountForUpdate", 1, pgx.ErrNoRows, auth.ErrInvalidSession, nil},
		{"owner read error", "GetOIDCIdentityUnlinkAccountForUpdate", 1, fault, fault, nil},
		{"owner password removed", "GetOIDCIdentityUnlinkAccountForUpdate", 1, nil, auth.ErrPasswordUnavailable, func(dest []any) { *dest[1].(*pgtype.Text) = pgtype.Text{} }},
		{"owner username malformed", "GetOIDCIdentityUnlinkAccountForUpdate", 1, nil, auth.ErrPasswordUnavailable, func(dest []any) { *dest[0].(*string) = " padded " }},
		{"login account disappeared", "GetAuthUserByUsername", 1, pgx.ErrNoRows, auth.ErrPasswordUnavailable, nil},
		{"login account read error", "GetAuthUserByUsername", 1, fault, fault, nil},
		{"login account owner mismatch", "GetAuthUserByUsername", 1, nil, auth.ErrPasswordUnavailable, func(dest []any) { *dest[0].(*string) = uuid.NewString() }},
		{"session read error", "GetPasswordSessionForUpdate", 1, fault, fault, nil},
		{"current binding disappeared", "GetOIDCIdentityForUnlink", 2, pgx.ErrNoRows, ErrIdentityLinkConflict, nil},
		{"current binding changed", "GetOIDCIdentityForUnlink", 2, nil, ErrIdentityLinkConflict, func(dest []any) { *dest[0].(*string) = "changed-subject" }},
		{"current binding read error", "GetOIDCIdentityForUnlink", 2, fault, fault, nil},
		{"session lock error", "LockPasswordUserSessionsForUnlink", 1, fault, fault, nil},
		{"delete error", "DeleteOIDCIdentityForUnlink", 1, fault, fault, nil},
		{"revoke error", "RevokePasswordUserSessions", 1, fault, fault, nil},
		{"audit insert error", "CreateOIDCIdentityLinkAudit", 1, fault, fault, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s := newIdentityUnlinkFixture(t)
			d := &unlinkFaultDatabase{Pool: f.pool, query: "-- name: " + tc.query + " ", occurrence: tc.occurrence, fault: tc.fault, change: tc.change}
			s.database = d
			before := unlinkCredentialSnapshot(t, f.pool)
			require.ErrorIs(t, s.Unlink(t.Context(), f.sessionID, f.userID, "company", " raw password "), tc.want)
			require.Equal(t, tc.occurrence, d.seen, "selected operation must be reached")
			require.Equal(t, tc.query != "GetPasswordAccountBySession", d.rollback)
			require.Equal(t, before, unlinkCredentialSnapshot(t, f.pool))
		})
	}
}

func TestIdentityUnlinkDatabaseDependencyAndCommitFailures(t *testing.T) {
	fault := errors.New("injected unlink dependency failure")
	for _, name := range []string{"proof owner mismatch", "begin", "policy", "audit context", "zero delete", "commit"} {
		t.Run(name, func(t *testing.T) {
			f, s := newIdentityUnlinkFixture(t)
			d := &unlinkFaultDatabase{Pool: f.pool}
			s.database = d
			want := fault
			switch name {
			case "proof owner mismatch":
				s.passwords = unlinkPasswordProofFunc(func(context.Context, string, string) (string, error) { return uuid.NewString(), nil })
				want = ErrPermissionDenied
			case "begin":
				d.beginError = fault
			case "policy":
				s.policy = unlinkFaultPolicy{fault}
			case "audit context":
				d.query = "select set_config("
				d.occurrence = 1
				d.fault = fault
			case "zero delete":
				d.query = "-- name: DeleteOIDCIdentityForUnlink "
				d.occurrence = 1
				d.zeroDelete = true
				want = ErrIdentityLinkConflict
			case "commit":
				d.commitError = fault
			}
			before := unlinkCredentialSnapshot(t, f.pool)
			require.ErrorIs(t, s.Unlink(t.Context(), f.sessionID, f.userID, "company", " raw password "), want)
			require.Equal(t, name != "proof owner mismatch" && name != "begin", d.rollback)
			require.Equal(t, before, unlinkCredentialSnapshot(t, f.pool))
		})
	}
}
