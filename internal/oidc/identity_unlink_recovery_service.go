package oidc

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// IdentityUnlinkRecoveryOperation is a server-issued, owner-bound recovery ticket.
type IdentityUnlinkRecoveryOperation struct {
	OperationID uuid.UUID
	ExpiresAt   time.Time
}

type IdentityUnlinkRecoveryService struct{ pool *pgxpool.Pool }

func NewIdentityUnlinkRecoveryService(pool *pgxpool.Pool) *IdentityUnlinkRecoveryService {
	return &IdentityUnlinkRecoveryService{pool: pool}
}

// parseRecoveryExpected validates cookie and canonical expected-user input.
func parseRecoveryExpected(sessionID, expectedUserID string) (pgtype.UUID, error) {
	if sessionID == "" {
		return pgtype.UUID{}, auth.ErrInvalidSession
	}
	id, err := uuid.Parse(expectedUserID)
	if err != nil || id == uuid.Nil || id.String() != strings.ToLower(expectedUserID) || expectedUserID != strings.ToLower(expectedUserID) {
		return pgtype.UUID{}, ErrInvalidInput
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}

// owner proves the cookie's persisted owner before opening a recovery transaction.
func (s *IdentityUnlinkRecoveryService) owner(ctx context.Context, sessionID string, expected pgtype.UUID) (pgtype.UUID, error) {
	owner, err := sqlc.New(s.pool).GetOIDCUnlinkRecoveryCookieOwner(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, auth.ErrInvalidSession
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	if owner != expected {
		return pgtype.UUID{}, ErrPermissionDenied
	}
	return owner, nil
}

// PrepareRecovery creates a short-lived operation for an active owner and exact live cookie.
func (s *IdentityUnlinkRecoveryService) PrepareRecovery(ctx context.Context, sessionID, expectedUserID string) (IdentityUnlinkRecoveryOperation, error) {
	ctx, cancel := context.WithTimeout(ctx, loginOperationTimeout)
	defer cancel()
	expected, err := parseRecoveryExpected(sessionID, expectedUserID)
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	if !utf8.ValidString(expectedUserID) {
		return IdentityUnlinkRecoveryOperation{}, ErrInvalidInput
	}
	owner, err := s.owner(ctx, sessionID, expected)
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	defer func() {
		rollbackContext, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancelRollback()
		_ = tx.Rollback(rollbackContext)
	}()
	q := sqlc.New(tx)
	_, err = q.LockOIDCUnlinkRecoveryUser(ctx, owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return IdentityUnlinkRecoveryOperation{}, auth.ErrInvalidSession
	}
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	user, err := q.GetOIDCUnlinkRecoveryUserState(ctx, owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return IdentityUnlinkRecoveryOperation{}, auth.ErrInvalidSession
	}
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	if user.Status != "active" || user.DeletedAt.Valid || user.Builtin || user.GroupKey == "guest" {
		return IdentityUnlinkRecoveryOperation{}, auth.ErrInvalidSession
	}
	cookie, err := q.LockOIDCUnlinkRecoveryCookie(ctx, sqlc.LockOIDCUnlinkRecoveryCookieParams{SessionID: sessionID, UserID: owner})
	if errors.Is(err, pgx.ErrNoRows) || cookie.RevokedAt.Valid {
		return IdentityUnlinkRecoveryOperation{}, auth.ErrInvalidSession
	}
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	clock, err := q.GetOIDCUnlinkRecoveryClock(ctx)
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	if !cookie.ExpiresAt.Time.After(clock.Time) {
		return IdentityUnlinkRecoveryOperation{}, auth.ErrInvalidSession
	}
	if _, err := q.DeleteOwnerExpiredOIDCUnlinkRecovery(ctx, sqlc.DeleteOwnerExpiredOIDCUnlinkRecoveryParams{UserID: owner, DatabaseTime: clock}); err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	count, err := q.CountOwnerOIDCUnlinkRecovery(ctx, owner)
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	if count >= 32 {
		return IdentityUnlinkRecoveryOperation{}, auth.ErrLoginRateLimited
	}
	operationID, err := uuid.NewRandom()
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	record, err := q.CreateOIDCUnlinkRecovery(ctx, sqlc.CreateOIDCUnlinkRecoveryParams{OperationID: pgtype.UUID{Bytes: operationID, Valid: true}, UserID: owner, DatabaseTime: clock})
	if err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return IdentityUnlinkRecoveryOperation{}, err
	}
	return IdentityUnlinkRecoveryOperation{OperationID: operationID, ExpiresAt: record.ExpiresAt.Time}, nil
}

// ExecuteRecovery replays an owner receipt or atomically revokes every owner session.
func (s *IdentityUnlinkRecoveryService) ExecuteRecovery(ctx context.Context, sessionID, expectedUserID, operationID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, loginOperationTimeout)
	defer cancel()
	expected, err := parseRecoveryExpected(sessionID, expectedUserID)
	if err != nil {
		return false, err
	}
	operation, err := uuid.Parse(operationID)
	if err != nil || operation == uuid.Nil || operation.String() != operationID || operation.Version() != 4 {
		return false, ErrInvalidInput
	}
	if !utf8.ValidString(expectedUserID) {
		return false, ErrInvalidInput
	}
	owner, err := s.owner(ctx, sessionID, expected)
	if err != nil {
		return false, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() {
		rollbackContext, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancelRollback()
		_ = tx.Rollback(rollbackContext)
	}()
	q := sqlc.New(tx)
	_, err = q.LockOIDCUnlinkRecoveryUser(ctx, owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, auth.ErrInvalidSession
	} else if err != nil {
		return false, err
	}
	user, err := q.GetOIDCUnlinkRecoveryUserState(ctx, owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, auth.ErrInvalidSession
	} else if err != nil {
		return false, err
	}
	if user.Builtin || user.GroupKey == "guest" {
		return false, auth.ErrInvalidSession
	}
	cookie, err := q.LockOIDCUnlinkRecoveryCookie(ctx, sqlc.LockOIDCUnlinkRecoveryCookieParams{SessionID: sessionID, UserID: owner})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, auth.ErrInvalidSession
	}
	if err != nil {
		return false, err
	}
	record, err := q.LockOwnerOIDCUnlinkRecovery(ctx, sqlc.LockOwnerOIDCUnlinkRecoveryParams{OperationID: pgtype.UUID{Bytes: operation, Valid: true}, UserID: owner})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrProviderConflict
	}
	if err != nil {
		return false, err
	}
	if record.State == "completed" {
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return true, nil
	}
	if record.State != "pending" {
		return false, ErrProviderConflict
	}
	if _, err := q.LockOwnerOIDCUnlinkRecoverySessions(ctx, owner); err != nil {
		return false, err
	}
	clock, err := q.GetOIDCUnlinkRecoveryClock(ctx)
	if err != nil {
		return false, err
	}
	if !record.ExpiresAt.Time.After(clock.Time) || (cookie.RevokedAt.Valid && record.CreatedAt.Time.After(cookie.RevokedAt.Time)) {
		return false, ErrProviderConflict
	}
	if err := q.RevokeOIDCUnlinkRecoverySessions(ctx, sqlc.RevokeOIDCUnlinkRecoverySessionsParams{UserID: owner, DatabaseTime: clock}); err != nil {
		return false, err
	}
	rows, err := q.CompleteOwnerOIDCUnlinkRecovery(ctx, sqlc.CompleteOwnerOIDCUnlinkRecoveryParams{OperationID: pgtype.UUID{Bytes: operation, Valid: true}, UserID: owner, DatabaseTime: clock})
	if err != nil {
		return false, err
	}
	if rows != 1 {
		return false, ErrProviderConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// CleanupExpired removes one bounded batch of expired recovery records.
func (s *IdentityUnlinkRecoveryService) CleanupExpired(ctx context.Context) (int64, error) {
	return sqlc.New(s.pool).DeleteExpiredOIDCUnlinkRecovery(ctx)
}

// RunCleanup starts the isolated ten-second recovery-record cleanup loop.
func (s *IdentityUnlinkRecoveryService) RunCleanup(ctx context.Context, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	run := func() {
		cycle, cancel := context.WithTimeout(ctx, loginAttemptCleanupCycleTimeout)
		defer cancel()
		if err := runOIDCUnlinkRecoveryCleanupCycle(cycle, s.CleanupExpired); err != nil && !errors.Is(err, context.Canceled) {
			logger.ErrorContext(ctx, "oidc_unlink_recovery_cleanup_failed", "category", "database")
		}
	}
	if ctx.Err() != nil {
		return
	}
	run()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

// runOIDCUnlinkRecoveryCleanupCycle caps each maintenance cycle at four batches.
func runOIDCUnlinkRecoveryCleanupCycle(ctx context.Context, cleanup func(context.Context) (int64, error)) error {
	for range 4 {
		count, err := cleanup(ctx)
		if err != nil {
			return err
		}
		if count < 500 {
			return nil
		}
	}
	return nil
}
