package oidc

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"net/mail"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/TomyJan/MoeURL/internal/auth"
	appdb "github.com/TomyJan/MoeURL/internal/db"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxExternalSubjectBytes = 1024

// DatabaseIdentityResolver maps verified provider subjects to local users transactionally.
type DatabaseIdentityResolver struct {
	pool *pgxpool.Pool
}

// NewDatabaseIdentityResolver creates an identity resolver backed by the application database.
func NewDatabaseIdentityResolver(pool *pgxpool.Pool) *DatabaseIdentityResolver {
	return &DatabaseIdentityResolver{pool: pool}
}

// ResolveOrCreate reuses a bound user or provisions one standard user for an allowed first login.
func (r *DatabaseIdentityResolver) ResolveOrCreate(ctx context.Context, provider RuntimeProvider, claims IdentityClaims) (auth.CurrentUser, error) {
	if r == nil || r.pool == nil {
		return auth.CurrentUser{}, ErrIdentityNotAllowed
	}
	if !validIdentityResolverInput(provider, claims) {
		return auth.CurrentUser{}, ErrIdentityNotAllowed
	}
	var result auth.CurrentUser
	err := appdb.WithAuditTx(ctx, r.pool, "", func(tx pgx.Tx) error {
		var err error
		result, err = r.resolveIn(ctx, tx, provider, claims)
		return err
	})
	return result, err
}

// resolveIn retains binding and account locks in the caller transaction.
func (r *DatabaseIdentityResolver) resolveIn(ctx context.Context, tx pgx.Tx, provider RuntimeProvider, claims IdentityClaims) (auth.CurrentUser, error) {
	if !validIdentityResolverInput(provider, claims) {
		return auth.CurrentUser{}, ErrIdentityNotAllowed
	}
	queries := sqlc.New(tx)
	lockedProvider, err := queries.GetEnabledOIDCProviderForUpdateByKey(ctx, provider.Key)
	if err != nil || !sameUUID(lockedProvider.ID, provider.ID) || lockedProvider.IssuerUrl != provider.IssuerURL || lockedProvider.ClientID != provider.ClientID || !sameProviderVersion(lockedProvider.UpdatedAt, provider.UpdatedAt) {
		return auth.CurrentUser{}, ErrLoginFailed
	}
	lockedMapping, err := decodeGroupMapping(lockedProvider.GroupMapping)
	if err != nil || !reflect.DeepEqual(lockedMapping, provider.GroupMapping) {
		return auth.CurrentUser{}, ErrLoginFailed
	}
	lockKey := uuid.UUID(provider.ID.Bytes).String() + ":" + claims.Subject
	if err := queries.LockExternalIdentityKey(ctx, lockKey); err != nil {
		return auth.CurrentUser{}, err
	}
	row, err := queries.GetExternalIdentityUser(ctx, sqlc.GetExternalIdentityUserParams{ProviderID: provider.ID, Subject: claims.Subject})
	if err == nil {
		if row.Status != "active" || row.DeletedAt.Valid {
			return auth.CurrentUser{}, ErrUserDisabled
		}
		var lockedUserID uuid.UUID
		if err := tx.QueryRow(ctx, `select id from app_user where id = $1 for update`, row.UserID).Scan(&lockedUserID); err != nil {
			return auth.CurrentUser{}, err
		}
		if err := queries.TouchExternalIdentity(ctx, sqlc.TouchExternalIdentityParams{ProviderID: provider.ID, Subject: claims.Subject}); err != nil {
			return auth.CurrentUser{}, err
		}
		if err := syncOIDCGroupMemberships(ctx, queries, provider, claims); err != nil {
			return auth.CurrentUser{}, err
		}
		return auth.ReadCurrentUserIn(ctx, tx, row.UserID)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return auth.CurrentUser{}, err
	}
	if !firstLoginAllowed(claims, provider.AllowedEmailDomains) {
		return auth.CurrentUser{}, ErrIdentityNotAllowed
	}
	userID := uuid.New()
	username := externalUsername(provider.Key, claims.Subject)
	nickname := externalNickname(provider.DisplayName, claims)
	createdID, err := queries.CreateOIDCUser(ctx, sqlc.CreateOIDCUserParams{ID: uuidToPGUUID(userID), Username: username, Nickname: nickname})
	if err != nil {
		return auth.CurrentUser{}, err
	}
	if err := queries.CreateExternalIdentity(ctx, sqlc.CreateExternalIdentityParams{ProviderID: provider.ID, Subject: claims.Subject, UserID: createdID}); err != nil {
		return auth.CurrentUser{}, err
	}
	row, err = queries.GetExternalIdentityUser(ctx, sqlc.GetExternalIdentityUserParams{ProviderID: provider.ID, Subject: claims.Subject})
	if err != nil {
		return auth.CurrentUser{}, err
	}
	if err := syncOIDCGroupMemberships(ctx, queries, provider, claims); err != nil {
		return auth.CurrentUser{}, err
	}
	return auth.ReadCurrentUserIn(ctx, tx, row.UserID)
}

func validIdentityResolverInput(provider RuntimeProvider, claims IdentityClaims) bool {
	return provider.ID.Valid && claims.Subject != "" && len(claims.Subject) <= maxExternalSubjectBytes && utf8.ValidString(claims.Subject)
}

// syncOIDCGroupMemberships atomically replaces the current provider/subject's
// automatic supplemental groups. Manual memberships and memberships sourced
// from other providers remain untouched by the source-scoped delete.
func syncOIDCGroupMemberships(ctx context.Context, queries *sqlc.Queries, provider RuntimeProvider, claims IdentityClaims) error {
	if !provider.GroupMapping.Enabled {
		return nil
	}
	if len(claims.Groups) == 0 || len(claims.Groups) > maxOIDCClaimGroups {
		return ErrLoginFailed
	}
	for _, value := range claims.Groups {
		if !utf8.ValidString(value) || value == "" || utf8.RuneCountInString(value) > maxOIDCExternalGroupRunes || hasControl(value) {
			return ErrLoginFailed
		}
	}
	groupKeys := make([]string, 0, len(provider.GroupMapping.Mappings))
	for _, mapping := range provider.GroupMapping.Mappings {
		groupKeys = append(groupKeys, mapping.GroupKey)
	}
	if len(groupKeys) > 0 {
		valid, err := queries.ValidateOIDCGroupMappingTargets(ctx, groupKeys)
		if err != nil {
			return err
		}
		if !valid.Valid || !valid.Bool {
			return ErrLoginFailed
		}
	}
	if _, err := queries.DeleteOIDCIdentityGroupMembershipsForIdentity(ctx, sqlc.DeleteOIDCIdentityGroupMembershipsForIdentityParams{
		ProviderID: provider.ID,
		Subject:    claims.Subject,
	}); err != nil {
		return err
	}
	mapping := mappingByExternalValue(provider.GroupMapping)
	seen := make(map[string]struct{}, len(claims.Groups))
	for _, externalValue := range claims.Groups {
		groupKey, ok := mapping[externalValue]
		if !ok {
			continue
		}
		if _, ok := seen[groupKey]; ok {
			continue
		}
		rows, err := queries.CreateOIDCIdentityGroupMembership(ctx, sqlc.CreateOIDCIdentityGroupMembershipParams{
			ProviderID: provider.ID,
			Subject:    claims.Subject,
			GroupKey:   groupKey,
		})
		if err != nil {
			return err
		}
		if rows != 1 {
			return ErrLoginFailed
		}
		seen[groupKey] = struct{}{}
	}
	return nil
}

func sameProviderVersion(current, snapshot pgtype.Timestamptz) bool {
	return current.Valid && snapshot.Valid && current.Time.Equal(snapshot.Time)
}

// firstLoginAllowed requires a verified mailbox in the provider's exact domain allowlist.
func firstLoginAllowed(claims IdentityClaims, allowedDomains []string) bool {
	if !claims.EmailVerified {
		return false
	}
	email := strings.TrimSpace(claims.Email)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		return false
	}
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 {
		return false
	}
	normalized, err := normalizeEmailDomains([]string{email[at+1:]})
	if err != nil {
		return false
	}
	for _, allowed := range allowedDomains {
		if normalized[0] == allowed {
			return true
		}
	}
	return false
}

// externalUsername derives a stable non-reversible local username from an external subject.
func externalUsername(providerKey string, subject string) string {
	digest := sha256.Sum256([]byte(subject))
	suffix := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))[:20]
	return "oidc-" + providerKey + "-" + suffix
}

// externalNickname selects and bounds a human-readable standard claim fallback.
func externalNickname(providerName string, claims IdentityClaims) string {
	for _, candidate := range []string{claims.Name, claims.PreferredUsername, emailLocalPart(claims.Email)} {
		candidate = strings.Join(strings.Fields(candidate), " ")
		if candidate != "" {
			return truncateRunes(candidate, 64)
		}
	}
	fallback := strings.Join(strings.Fields(providerName), " ") + " user"
	return truncateRunes(strings.TrimSpace(fallback), 64)
}

// emailLocalPart extracts a nickname candidate from a syntactically simple mailbox.
func emailLocalPart(value string) string {
	value = strings.TrimSpace(value)
	if at := strings.LastIndexByte(value, '@'); at > 0 {
		return value[:at]
	}
	return ""
}

// truncateRunes preserves UTF-8 while enforcing a Unicode code-point limit.
func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}

var _ IdentityResolver = (*DatabaseIdentityResolver)(nil)
