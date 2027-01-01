package oidc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TomyJan/MoeURL/internal/auth"
	appdb "github.com/TomyJan/MoeURL/internal/db"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/loginpolicy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const identityLinkVerifierPurpose = "identity-link-verifier"
const identityLinkPureOIDCVerifierPurpose = "identity-link-pure-oidc-verifier"

type identityLinkDatabase interface {
	sqlc.DBTX
	Begin(context.Context) (pgx.Tx, error)
}

// IdentityLinkService binds verified external identities without issuing sessions or applying groups.
type IdentityLinkService struct {
	database                  identityLinkDatabase
	passwords                 CurrentPasswordProver
	unlinkPolicy              auth.LoginPolicy
	protocol                  Protocol
	secrets                   *SecretBox
	publicBaseURL             string
	allowInsecureLoopback     bool
	random                    io.Reader
	startSlots, callbackSlots chan struct{}
}

// NewIdentityLinkService uses the same password service as login and password changes.
func NewIdentityLinkService(pool *pgxpool.Pool, passwords CurrentPasswordProver, protocol Protocol, secrets *SecretBox, publicBaseURL string, allowInsecureLoopback bool) *IdentityLinkService {
	return &IdentityLinkService{database: pool, passwords: passwords, unlinkPolicy: loginpolicy.NewService(pool, nil), protocol: protocol, secrets: secrets, publicBaseURL: strings.TrimSuffix(publicBaseURL, "/"), allowInsecureLoopback: allowInsecureLoopback, random: rand.Reader, startSlots: make(chan struct{}, 16), callbackSlots: make(chan struct{}, 8)}
}
func (s *IdentityLinkService) runtimeAvailable() bool {
	return s.secrets != nil && s.protocol != nil && s.publicBaseURL != ""
}

// List resolves the exact live session before projecting private provider status.
func (s *IdentityLinkService) List(ctx context.Context, sessionID, expectedUserID string) (IdentityLinkList, error) {
	ctx, cancel := context.WithTimeout(ctx, loginOperationTimeout)
	defer cancel()
	account, err := s.account(ctx, sessionID, expectedUserID)
	if err != nil {
		return IdentityLinkList{}, err
	}
	id, _ := uuid.Parse(account.UserID)
	rows, err := sqlc.New(s.database).ListOIDCIdentityLinkProviders(ctx, uuidToPGUUID(id))
	if err != nil {
		return IdentityLinkList{}, err
	}
	canPassword := account.PasswordHash.Valid && auth.SupportsLocalPassword(account.PasswordHash.String)
	canPure, recent := false, false
	if !account.PasswordHash.Valid {
		state, stateErr := s.reauthenticationState(ctx, sessionID, expectedUserID)
		if stateErr != nil {
			return IdentityLinkList{}, stateErr
		}
		canPure, recent = state.HasExistingIdentity, state.RecentSession
	}
	canUnlink, err := s.canUnlink(ctx, account)
	if err != nil {
		return IdentityLinkList{}, err
	}
	result := IdentityLinkList{CanUnlink: canUnlink, CanLink: s.runtimeAvailable() && (canPassword || canPure), RequiresPassword: canPassword, ReauthenticationRequired: canPure && !recent, Providers: make([]IdentityLinkProvider, 0, len(rows))}
	for _, row := range rows {
		available := row.Available && s.runtimeAvailable()
		if available {
			_, err := s.loadProvider(ctx, row.Key)
			if err != nil {
				if errors.Is(err, ErrRuntimeUnavailable) || errors.Is(err, ErrSecretUnavailable) || errors.Is(err, ErrProviderNotFound) {
					available = false
				} else {
					return IdentityLinkList{}, err
				}
			}
		}
		result.Providers = append(result.Providers, IdentityLinkProvider{row.Key, row.DisplayName, available, row.Linked})
	}
	return result, nil
}

// canUnlink projects the local fallback only; Unlink rechecks it under transaction locks.
func (s *IdentityLinkService) canUnlink(ctx context.Context, account sqlc.GetPasswordAccountBySessionRow) (bool, error) {
	// The unlink endpoint is protected by SameOrigin using the configured canonical
	// origin. Do not advertise an action that the HTTP boundary must reject when
	// OIDC's paired public-origin and encryption-key configuration is unavailable.
	if !s.runtimeAvailable() {
		return false, nil
	}
	if !account.PasswordHash.Valid || !auth.SupportsLocalPassword(account.PasswordHash.String) {
		return false, nil
	}
	username := strings.TrimSpace(account.Username)
	if username == "" || username != account.Username {
		return false, nil
	}
	if s.unlinkPolicy == nil {
		return false, ErrRuntimeUnavailable
	}
	enabled, err := s.unlinkPolicy.LocalLoginEnabled(ctx)
	if err != nil || !enabled {
		return false, err
	}
	login, err := sqlc.New(s.database).GetAuthUserByUsername(ctx, username)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return login.UserID == account.UserID, nil
}

func (s *IdentityLinkService) reauthenticationState(ctx context.Context, sessionID, userID string) (sqlc.GetOIDCIdentityLinkReauthenticationStateRow, error) {
	row, err := sqlc.New(s.database).GetOIDCIdentityLinkReauthenticationState(ctx, sqlc.GetOIDCIdentityLinkReauthenticationStateParams{SessionID: sessionID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, auth.ErrInvalidSession
	}
	return row, err
}
func (s *IdentityLinkService) account(ctx context.Context, sessionID, expectedUserID string) (sqlc.GetPasswordAccountBySessionRow, error) {
	id, err := uuid.Parse(expectedUserID)
	if err != nil || id == uuid.Nil || id.String() != expectedUserID {
		return sqlc.GetPasswordAccountBySessionRow{}, ErrInvalidInput
	}
	if sessionID == "" {
		return sqlc.GetPasswordAccountBySessionRow{}, auth.ErrInvalidSession
	}
	row, err := sqlc.New(s.database).GetPasswordAccountBySession(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, auth.ErrInvalidSession
	}
	if err != nil {
		return row, err
	}
	if row.UserID != expectedUserID {
		return row, ErrPermissionDenied
	}
	return row, nil
}

// Start proves the current password or recent OIDC session before saving a bound attempt.
func (s *IdentityLinkService) Start(ctx context.Context, sessionID, expectedUserID, providerKey, currentPassword string) (IdentityLinkStart, error) {
	if !acquireLoginSlot(s.startSlots) {
		return IdentityLinkStart{}, auth.ErrLoginRateLimited
	}
	defer releaseLoginSlot(s.startSlots)
	ctx, cancel := context.WithTimeout(ctx, loginOperationTimeout)
	defer cancel()
	account, err := s.account(ctx, sessionID, expectedUserID)
	if err != nil {
		return IdentityLinkStart{}, err
	}
	userID := expectedUserID
	pureOIDC := !account.PasswordHash.Valid
	if pureOIDC {
		state, stateErr := s.reauthenticationState(ctx, sessionID, expectedUserID)
		if stateErr != nil {
			return IdentityLinkStart{}, stateErr
		}
		if !state.HasExistingIdentity || !state.RecentSession {
			return IdentityLinkStart{}, ErrOIDCReauthenticationRequired
		}
	} else {
		userID, err = s.passwords.VerifyCurrentPassword(ctx, sessionID, currentPassword)
		if err != nil {
			return IdentityLinkStart{}, err
		}
		if userID != expectedUserID {
			return IdentityLinkStart{}, ErrPermissionDenied
		}
	}
	provider, err := s.loadProvider(ctx, providerKey)
	if err != nil {
		return IdentityLinkStart{}, err
	}
	tokens := [4]string{}
	for i := range tokens {
		raw := make([]byte, 32)
		if _, err := io.ReadFull(s.random, raw); err != nil {
			return IdentityLinkStart{}, err
		}
		tokens[i] = base64.RawURLEncoding.EncodeToString(raw)
	}
	state, nonce, verifier, browser := tokens[0], tokens[1], tokens[2], tokens[3]
	stateHash := sha256.Sum256([]byte(state))
	nonceHash := sha256.Sum256([]byte(nonce))
	sessionHash := sha256.Sum256([]byte(sessionID))
	browserHash := sha256.Sum256([]byte(browser))
	purpose := identityLinkVerifierPurpose
	if pureOIDC {
		purpose = identityLinkPureOIDCVerifierPurpose
	}
	ciphertext, err := s.secrets.Seal(purpose, base64.RawURLEncoding.EncodeToString(stateHash[:]), []byte(verifier))
	if err != nil {
		return IdentityLinkStart{}, err
	}
	var attempt sqlc.OidcIdentityLinkAttempt
	err = s.transaction(ctx, "", func(q *sqlc.Queries) error {
		if err := s.lockProvider(ctx, q, provider); err != nil {
			if errors.Is(err, ErrLoginFailed) {
				return ErrProviderNotFound
			}
			return err
		}
		if err := s.lockActor(ctx, q, userID, sessionID, pureOIDC); err != nil {
			return err
		}
		id, _ := uuid.Parse(userID)
		if _, err := q.GetOIDCIdentityLinkForUserProvider(ctx, sqlc.GetOIDCIdentityLinkForUserProviderParams{ProviderID: provider.ID, UserID: uuidToPGUUID(id)}); err == nil {
			return ErrIdentityLinkConflict
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var err error
		attempt, err = q.CreateOIDCIdentityLinkAttempt(ctx, sqlc.CreateOIDCIdentityLinkAttemptParams{StateHash: stateHash[:], ProviderID: provider.ID, ProviderUpdatedAt: provider.UpdatedAt, UserID: uuidToPGUUID(id), SessionHash: sessionHash[:], NonceHash: nonceHash[:], BrowserBindingHash: browserHash[:], VerifierCiphertext: ciphertext})
		return err
	})
	if err != nil {
		return IdentityLinkStart{}, err
	}
	challenge := sha256.Sum256([]byte(verifier))
	return IdentityLinkStart{AuthorizationURL: s.protocol.AuthorizationURL(provider, s.callbackURL(provider.Key), state, nonce, base64.RawURLEncoding.EncodeToString(challenge[:])), ExpiresAt: attempt.ExpiresAt.Time, BrowserBinding: browser, BindingCookieName: identityLinkCookieName(state)}, nil
}

// Callback consumes proof before upstream exchange, then atomically creates the binding and its audit.
func (s *IdentityLinkService) Callback(ctx context.Context, sessionID, providerKey, code, state, browser string) error {
	if !acquireLoginSlot(s.callbackSlots) {
		return auth.ErrLoginRateLimited
	}
	defer releaseLoginSlot(s.callbackSlots)
	ctx, cancel := context.WithTimeout(ctx, loginOperationTimeout)
	defer cancel()
	if state == "" || browser == "" {
		return ErrLoginFailed
	}
	stateHash := sha256.Sum256([]byte(state))
	browserHash := sha256.Sum256([]byte(browser))
	attempt, err := sqlc.New(s.database).ConsumeOIDCIdentityLinkAttempt(ctx, sqlc.ConsumeOIDCIdentityLinkAttemptParams{StateHash: stateHash[:], BrowserBindingHash: browserHash[:]})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrLoginFailed
	}
	if err != nil {
		return err
	}
	if code == "" || !attempt.ExpiresAt.Valid || !attempt.DatabaseTime.Valid || !attempt.ExpiresAt.Time.After(attempt.DatabaseTime.Time) {
		return ErrLoginFailed
	}
	sessionHash := sha256.Sum256([]byte(sessionID))
	if sessionID == "" || subtle.ConstantTimeCompare(sessionHash[:], attempt.SessionHash) != 1 {
		return auth.ErrInvalidSession
	}
	provider, err := s.loadProvider(ctx, providerKey)
	if err != nil {
		return err
	}
	if !sameUUID(provider.ID, attempt.ProviderID) || !sameProviderVersion(provider.UpdatedAt, attempt.ProviderUpdatedAt) {
		return ErrLoginFailed
	}
	verifier, err := s.secrets.Open(identityLinkVerifierPurpose, base64.RawURLEncoding.EncodeToString(stateHash[:]), attempt.VerifierCiphertext)
	pureOIDC := err != nil
	if err != nil {
		verifier, err = s.secrets.Open(identityLinkPureOIDCVerifierPurpose, base64.RawURLEncoding.EncodeToString(stateHash[:]), attempt.VerifierCiphertext)
	}
	if err != nil {
		return ErrLoginFailed
	}
	claims, err := s.protocol.ExchangeAndVerify(ctx, provider, s.callbackURL(provider.Key), code, string(verifier))
	if err != nil {
		return ErrLoginFailed
	}
	nonce := sha256.Sum256([]byte(claims.Nonce))
	if subtle.ConstantTimeCompare(nonce[:], attempt.NonceHash) != 1 {
		return ErrLoginFailed
	}
	if claims.Subject == "" || len(claims.Subject) > maxExternalSubjectBytes || !utf8.ValidString(claims.Subject) || !firstLoginAllowed(claims, provider.AllowedEmailDomains) {
		return ErrIdentityNotAllowed
	}
	userID := uuid.UUID(attempt.UserID.Bytes).String()
	err = s.transaction(ctx, userID, func(q *sqlc.Queries) error {
		if err := s.lockProvider(ctx, q, provider); err != nil {
			return err
		}
		if err := q.LockExternalIdentityKey(ctx, uuid.UUID(provider.ID.Bytes).String()+":"+claims.Subject); err != nil {
			return err
		}
		if err := s.lockActor(ctx, q, userID, sessionID, pureOIDC); err != nil {
			return err
		}
		owner, err := q.GetExternalIdentityUser(ctx, sqlc.GetExternalIdentityUserParams{ProviderID: provider.ID, Subject: claims.Subject})
		if err == nil {
			if owner.UserID == userID {
				return nil
			}
			return ErrIdentityLinkConflict
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := q.GetOIDCIdentityLinkForUserProvider(ctx, sqlc.GetOIDCIdentityLinkForUserProviderParams{ProviderID: provider.ID, UserID: attempt.UserID}); err == nil {
			return ErrIdentityLinkConflict
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := q.CreateExternalIdentity(ctx, sqlc.CreateExternalIdentityParams{ProviderID: provider.ID, Subject: claims.Subject, UserID: attempt.UserID}); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrIdentityLinkConflict
			}
			return err
		}
		return q.CreateOIDCIdentityLinkAudit(ctx, userID)
	})
	return err
}
func (s *IdentityLinkService) loadProvider(ctx context.Context, key string) (RuntimeProvider, error) {
	if !s.runtimeAvailable() {
		return RuntimeProvider{}, ErrRuntimeUnavailable
	}
	row, err := sqlc.New(s.database).GetEnabledOIDCProviderByKey(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return RuntimeProvider{}, ErrProviderNotFound
	}
	if err != nil {
		return RuntimeProvider{}, err
	}
	return runtimeProviderFromRow(row, s.secrets, s.allowInsecureLoopback)
}
func (s *IdentityLinkService) lockProvider(ctx context.Context, q *sqlc.Queries, snapshot RuntimeProvider) error {
	row, err := q.GetEnabledOIDCProviderForUpdateByKey(ctx, snapshot.Key)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrLoginFailed
	}
	if err != nil {
		return err
	}
	current, err := runtimeProviderFromRow(row, s.secrets, s.allowInsecureLoopback)
	if err != nil || !reflect.DeepEqual(current, snapshot) {
		return ErrLoginFailed
	}
	return nil
}
func (s *IdentityLinkService) lockActor(ctx context.Context, q *sqlc.Queries, userID, sessionID string, pureOIDC bool) error {
	hash, err := q.GetPasswordAccountForUpdate(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrInvalidSession
	}
	if err != nil {
		return err
	}
	if pureOIDC && hash.Valid {
		return ErrOIDCReauthenticationRequired
	}
	if !pureOIDC && (!hash.Valid || !auth.SupportsLocalPassword(hash.String)) {
		return auth.ErrPasswordUnavailable
	}
	_, err = q.GetPasswordSessionForUpdate(ctx, sqlc.GetPasswordSessionForUpdateParams{SessionID: sessionID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.ErrInvalidSession
	}
	if err != nil {
		return err
	}
	if pureOIDC {
		state, stateErr := q.GetOIDCIdentityLinkReauthenticationState(ctx, sqlc.GetOIDCIdentityLinkReauthenticationStateParams{SessionID: sessionID, UserID: userID})
		if stateErr != nil {
			return stateErr
		}
		if !state.HasExistingIdentity || !state.RecentSession {
			return ErrOIDCReauthenticationRequired
		}
	}
	return nil
}
func (s *IdentityLinkService) transaction(ctx context.Context, actor string, fn func(*sqlc.Queries) error) error {
	tx, err := s.database.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(rollback)
	}()
	if actor != "" {
		if err := appdb.SetAuditContext(ctx, tx, actor); err != nil {
			return err
		}
	}
	if err := fn(sqlc.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *IdentityLinkService) callbackURL(key string) string {
	return s.publicBaseURL + identityLinkCallbackPath(key)
}
func identityLinkCallbackPath(key string) string {
	return "/api/v1/account/oidc/" + key + "/link/callback"
}
func identityLinkCookieName(state string) string {
	hash := sha256.Sum256([]byte(state))
	return "moeurl_oidc_link_" + base64.RawURLEncoding.EncodeToString(hash[:12])
}

var _ IdentityLinkPort = (*IdentityLinkService)(nil)
