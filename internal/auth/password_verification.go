package auth

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/jackc/pgx/v5"
)

// VerifyCurrentPassword proves the live session owner's existing local password and returns only that user's UUID.
// It shares login admission and failure state without changing credentials, sessions, or audit records.
func (s *Service) VerifyCurrentPassword(ctx context.Context, sessionID string, currentPassword string) (string, error) {
	if currentPassword == "" || !utf8.ValidString(currentPassword) || len(currentPassword) > 4096 {
		return "", ErrInvalidPasswordInput
	}
	if sessionID == "" {
		return "", ErrInvalidSession
	}
	select {
	case s.loginSlots <- struct{}{}:
		defer func() { <-s.loginSlots }()
	default:
		return "", ErrLoginRateLimited
	}
	operationContext, cancelOperation := context.WithTimeout(context.WithoutCancel(ctx), s.loginOperationTimeout)
	defer cancelOperation()
	account, err := sqlc.New(s.pool).GetPasswordAccountBySession(operationContext, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInvalidSession
	}
	if err != nil {
		return "", err
	}
	tx, err := s.pool.Begin(operationContext)
	if err != nil {
		return "", err
	}
	defer func() {
		rollbackContext, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), s.loginRollbackTimeout)
		defer cancelRollback()
		_ = tx.Rollback(rollbackContext)
	}()
	queries := sqlc.New(tx)
	usernameHash := hashLoginUsername(account.Username)
	attempt, err := lockOrCreateLoginAttempt(operationContext, queries, usernameHash)
	if err != nil {
		return "", err
	}
	if attempt.BlockedUntil.Valid && attempt.BlockedUntil.Time.After(attempt.DatabaseTime.Time) {
		return "", ErrLoginRateLimited
	}
	passwordHash, err := queries.GetPasswordAccountForUpdate(operationContext, account.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInvalidSession
	}
	if err != nil {
		return "", err
	}
	if !passwordHash.Valid || !isSupportedPasswordHash(passwordHash.String) {
		return "", ErrPasswordUnavailable
	}
	// A new statement after the user lock observes revocations committed by its preceding owner.
	if _, err := queries.GetPasswordSessionForUpdate(operationContext, sqlc.GetPasswordSessionForUpdateParams{SessionID: sessionID, UserID: account.UserID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrInvalidSession
		}
		return "", err
	}
	select {
	case s.passwordVerificationSlots <- struct{}{}:
		defer func() { <-s.passwordVerificationSlots }()
	default:
		return "", ErrLoginRateLimited
	}
	if !s.verifyPassword(currentPassword, passwordHash.String) {
		failure, err := queries.RecordAuthLoginFailure(operationContext, sqlc.RecordAuthLoginFailureParams{UsernameHash: usernameHash, FailureThreshold: LoginFailureThreshold})
		if err != nil {
			return "", err
		}
		if err := tx.Commit(operationContext); err != nil {
			return "", err
		}
		if failure.FailedAttempts >= LoginFailureThreshold && failure.BlockedUntil.Valid {
			return "", ErrLoginRateLimited
		}
		return "", ErrInvalidCredentials
	}
	if _, err := queries.DeleteAuthLoginAttempt(operationContext, usernameHash); err != nil {
		return "", err
	}
	if err := tx.Commit(operationContext); err != nil {
		return "", err
	}
	return account.UserID, nil
}

// SupportsLocalPassword reports whether the stored hash supports current local credential proof.
func SupportsLocalPassword(encodedHash string) bool { return isSupportedPasswordHash(encodedHash) }
