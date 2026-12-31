package oidc

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TomyJan/MoeURL/internal/auth"
	appdb "github.com/TomyJan/MoeURL/internal/db"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// IdentityUnlinkPolicy locks the persisted local-login admission setting.
type IdentityUnlinkPolicy interface {
	LockLocalLogin(context.Context, pgx.Tx) (bool, error)
}

// IdentityUnlinkService removes only the authenticated owner's selected binding.
// It remains unregistered until the durable recovery flow is integrated.
type IdentityUnlinkService struct {
	database  identityLinkDatabase
	passwords CurrentPasswordProver
	policy    IdentityUnlinkPolicy
}

// NewIdentityUnlinkService requires the shared password prover and real login policy.
func NewIdentityUnlinkService(pool *pgxpool.Pool, passwords CurrentPasswordProver, policy IdentityUnlinkPolicy) *IdentityUnlinkService {
	service := &IdentityUnlinkService{passwords: passwords, policy: policy}
	if pool != nil {
		service.database = pool
	}
	return service
}

// Unlink atomically removes one identity, its automatic memberships, and all owner sessions.
func (s *IdentityUnlinkService) Unlink(ctx context.Context, sessionID, expectedUserID, providerKey, currentPassword string) error {
	id, err := uuid.Parse(expectedUserID)
	if err != nil || id == uuid.Nil || id.String() != expectedUserID || providerKey == "" {
		return ErrInvalidInput
	}
	if sessionID == "" {
		return auth.ErrInvalidSession
	}
	if currentPassword == "" || len(currentPassword) > 4096 || !utf8.ValidString(currentPassword) {
		return auth.ErrInvalidPasswordInput
	}
	if s.database == nil || s.passwords == nil || s.policy == nil {
		return ErrRuntimeUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, loginOperationTimeout)
	defer cancel()
	account, err := sqlc.New(s.database).GetPasswordAccountBySession(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrInvalidSession
	}
	if err != nil {
		return err
	}
	if account.UserID != expectedUserID {
		return ErrPermissionDenied
	}
	provedUser, err := s.passwords.VerifyCurrentPassword(ctx, sessionID, currentPassword)
	if err != nil {
		return err
	}
	if provedUser != expectedUserID {
		return ErrPermissionDenied
	}
	// Password proof has committed and released its user/session locks before this transaction.
	tx, err := s.database.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		rollback, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancelRollback()
		_ = tx.Rollback(rollback)
	}()
	enabled, err := s.policy.LockLocalLogin(ctx, tx)
	if err != nil {
		return err
	}
	if !enabled {
		return auth.ErrLoginMethodUnavailable
	}
	q := sqlc.New(tx)
	providerID, err := q.LockOIDCIdentityProviderForUnlink(ctx, providerKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrProviderNotFound
	}
	if err != nil {
		return err
	}
	binding := sqlc.GetOIDCIdentityForUnlinkParams{ProviderID: providerID, UserID: uuidToPGUUID(id)}
	subject, err := q.GetOIDCIdentityForUnlink(ctx, binding)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrIdentityLinkConflict
	}
	if err != nil {
		return err
	}
	if err := q.LockExternalIdentityKey(ctx, uuid.UUID(providerID.Bytes).String()+":"+subject); err != nil {
		return err
	}
	locked, err := q.GetOIDCIdentityUnlinkAccountForUpdate(ctx, expectedUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrInvalidSession
	}
	if err != nil {
		return err
	}
	if !locked.PasswordHash.Valid || !auth.SupportsLocalPassword(locked.PasswordHash.String) {
		return auth.ErrPasswordUnavailable
	}
	username := strings.TrimSpace(locked.Username)
	if username == "" || username != locked.Username {
		return auth.ErrPasswordUnavailable
	}
	loginAccount, err := q.GetAuthUserByUsername(ctx, username)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrPasswordUnavailable
	}
	if err != nil {
		return err
	}
	if loginAccount.UserID != expectedUserID {
		return auth.ErrPasswordUnavailable
	}
	if _, err := q.GetPasswordSessionForUpdate(ctx, sqlc.GetPasswordSessionForUpdateParams{SessionID: sessionID, UserID: expectedUserID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.ErrInvalidSession
		}
		return err
	}
	currentSubject, err := q.GetOIDCIdentityForUnlink(ctx, binding)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && currentSubject != subject) {
		return ErrIdentityLinkConflict
	}
	if err != nil {
		return err
	}
	if _, err := q.LockPasswordUserSessionsForUnlink(ctx, expectedUserID); err != nil {
		return err
	}
	if err := appdb.SetAuditContext(ctx, tx, expectedUserID); err != nil {
		return err
	}
	deleted, err := q.DeleteOIDCIdentityForUnlink(ctx, sqlc.DeleteOIDCIdentityForUnlinkParams{ProviderID: providerID, Subject: subject, UserID: uuidToPGUUID(id)})
	if err != nil {
		return err
	}
	if deleted != 1 {
		return ErrIdentityLinkConflict
	}
	if err := q.RevokePasswordUserSessions(ctx, expectedUserID); err != nil {
		return err
	}
	if err := q.CreateOIDCIdentityLinkAudit(ctx, expectedUserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
