package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type sessionErrReader struct{}

// TestSessionServiceCreateInUsesTransaction verifies token, lifetime and write failures.
func TestSessionServiceCreateInUsesTransaction(t *testing.T) {
	for _, fail := range []bool{false, true} {
		tx := &sessionInsertTx{}
		if fail {
			tx.err = errors.New("insert failed")
		}
		before := time.Now().UTC()
		session, err := NewSessionService(nil, time.Hour).CreateIn(t.Context(), tx, "user-id")
		if fail {
			if !errors.Is(err, tx.err) || session.ID != "" {
				t.Fatalf("failed insert session=%#v err=%v", session, err)
			}
			continue
		}
		if err != nil || len(session.ID) != 43 || session.UserID != "user-id" || session.ExpiresAt.Before(before.Add(time.Hour)) || session.ExpiresAt.After(time.Now().UTC().Add(time.Hour)) {
			t.Fatalf("session=%#v err=%v", session, err)
		}
		if !strings.Contains(tx.query, "CreateAuthSession") || tx.args[0] != session.ID || tx.args[1] != session.UserID || !tx.args[2].(pgtype.Timestamptz).Time.Equal(session.ExpiresAt) {
			t.Fatalf("transaction insert=%q %#v", tx.query, tx.args)
		}
	}
}

type sessionInsertTx struct {
	pgx.Tx
	query string
	args  []any
	err   error
}

func (tx *sessionInsertTx) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	tx.query, tx.args = query, args
	return pgconn.NewCommandTag("INSERT 0 1"), tx.err
}

// Read returns the configured entropy-source failure for the test double.
func (sessionErrReader) Read([]byte) (int, error) {
	return 0, errors.New("random failed")
}

// TestSessionServiceCreateReturnsRandomError verifies session service create returns random error.
func TestSessionServiceCreateReturnsRandomError(t *testing.T) {
	original := sessionRandomReader
	sessionRandomReader = sessionErrReader{}
	t.Cleanup(func() {
		sessionRandomReader = original
	})

	service := NewSessionService(nil, time.Hour)

	_, err := service.Create(context.Background(), "user-id")
	if err == nil {
		t.Fatal("expected random error")
	}
}
