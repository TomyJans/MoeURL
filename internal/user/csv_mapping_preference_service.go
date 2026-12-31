package user

import (
	"context"
	"errors"
	"github.com/TomyJan/MoeURL/internal/auth"
	appdb "github.com/TomyJan/MoeURL/internal/db"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"reflect"
	"time"
)

// CSVMappingColumns contains only positions, with null representing an explicitly unused field.
type CSVMappingColumns struct {
	Target                   int16  `json:"target"`
	Title                    *int16 `json:"title"`
	Tags                     *int16 `json:"tags"`
	CustomSlug               *int16 `json:"customSlug"`
	RedirectMode             *int16 `json:"redirectMode"`
	ExpiresAt                *int16 `json:"expiresAt"`
	MaxVisits                *int16 `json:"maxVisits"`
	IntermediateDelaySeconds *int16 `json:"intermediateDelaySeconds"`
}

// CSVMappingConfig is the complete, versioned eight-field position preset.
type CSVMappingConfig struct {
	SchemaVersion int16             `json:"schemaVersion"`
	ColumnCount   int16             `json:"columnCount"`
	Columns       CSVMappingColumns `json:"columns"`
}

// CSVMappingPreference distinguishes never-created presets from cleared version rows.
type CSVMappingPreference struct {
	Config    *CSVMappingConfig `json:"config"`
	UpdatedAt *string           `json:"updatedAt"`
}
type CSVMappingPreferenceResult struct {
	Preference CSVMappingPreference `json:"preference"`
}
type UpdateCSVMappingPreferenceInput struct {
	Config            *CSVMappingConfig
	ExpectedUpdatedAt *string
}

// CSVMappingPreferenceService uses an independent version and a current complete authority snapshot.
type CSVMappingPreferenceService struct {
	pool        *pgxpool.Pool
	q           *sqlc.Queries
	permissions *permission.DatabaseService
}

func NewCSVMappingPreferenceService(pool *pgxpool.Pool) *CSVMappingPreferenceService {
	return &CSVMappingPreferenceService{pool: pool, q: sqlc.New(pool), permissions: permission.NewDatabaseService(pool)}
}

func csvMappingPositions(config *CSVMappingConfig) [8]*int16 {
	c := &config.Columns
	return [8]*int16{&c.Target, c.Title, c.Tags, c.CustomSlug, c.RedirectMode, c.ExpiresAt, c.MaxVisits, c.IntermediateDelaySeconds}
}
func validateCSVMappingConfig(config *CSVMappingConfig) error {
	if config == nil {
		return nil
	}
	if config.SchemaVersion != 1 || config.ColumnCount < 1 || config.ColumnCount > 8 {
		return ErrInvalidInput
	}
	var seen [8]bool
	for _, index := range csvMappingPositions(config) {
		if index == nil {
			continue
		}
		if *index < 0 || *index >= config.ColumnCount || seen[*index] {
			return ErrInvalidInput
		}
		seen[*index] = true
	}
	return nil
}
func csvMappingAuthority(snapshot permission.Snapshot, config *CSVMappingConfig) error {
	if !snapshot.Has(permission.ShortLinkCreate) || !snapshot.Has(permission.DomainUseDefault) {
		return ErrPermissionDenied
	}
	if config == nil {
		return nil
	}
	for i, index := range csvMappingPositions(config) {
		if i == 0 || index == nil {
			continue
		}
		if !snapshot.Has(permission.ShortLinkSetMetadata) || (i >= 3 && !snapshot.Has(permission.ShortLinkCustomSlug)) {
			return ErrPermissionDenied
		}
	}
	return nil
}

// Get locks the account and complete sorted group set before reading a coherent preset snapshot.
func (s *CSVMappingPreferenceService) Get(ctx context.Context, actor auth.CurrentUser) (CSVMappingPreferenceResult, error) {
	id, err := listPreferenceActorID(actor)
	if err != nil {
		return CSVMappingPreferenceResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result CSVMappingPreferenceResult
	err = appdb.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		account, err := q.ShareCSVMappingPreferenceUser(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPermissionDenied
		}
		if err != nil {
			return err
		}
		if account.Status != "active" || account.Builtin || account.DeletedAt.Valid {
			return ErrPermissionDenied
		}
		snapshot, err := permission.ResolveForAccountLockedIn(ctx, tx, s.permissions, actor.ID, "")
		if err != nil {
			return err
		}
		if err = csvMappingAuthority(snapshot, nil); err != nil {
			return err
		}
		row, err := q.GetUserCSVMappingPreference(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		result = csvMappingPreferenceResult(row)
		return nil
	})
	if err != nil {
		return CSVMappingPreferenceResult{}, err
	}
	return result, nil
}

// Update checks current permissions and the exact version before detecting a legal no-op.
func (s *CSVMappingPreferenceService) Update(ctx context.Context, actor auth.CurrentUser, input UpdateCSVMappingPreferenceInput) (CSVMappingPreferenceResult, error) {
	return s.write(ctx, actor, input, false)
}

// Recover fences every earlier expected version while retaining the configuration read under lock.
func (s *CSVMappingPreferenceService) Recover(ctx context.Context, actor auth.CurrentUser) (CSVMappingPreferenceResult, error) {
	return s.write(ctx, actor, UpdateCSVMappingPreferenceInput{}, true)
}

// write serializes preference changes and explicit recovery fences with the same authority and audit locks.
func (s *CSVMappingPreferenceService) write(ctx context.Context, actor auth.CurrentUser, input UpdateCSVMappingPreferenceInput, recovering bool) (CSVMappingPreferenceResult, error) {
	id, err := listPreferenceActorID(actor)
	if err != nil {
		return CSVMappingPreferenceResult{}, err
	}
	if err = validateCSVMappingConfig(input.Config); err != nil {
		return CSVMappingPreferenceResult{}, err
	}
	var expected pgtype.Timestamptz
	if input.ExpectedUpdatedAt != nil {
		if !preferencesVersionPattern.MatchString(*input.ExpectedUpdatedAt) {
			return CSVMappingPreferenceResult{}, ErrInvalidInput
		}
		parsed, err := time.Parse(time.RFC3339Nano, *input.ExpectedUpdatedAt)
		if err != nil || parsed.IsZero() {
			return CSVMappingPreferenceResult{}, ErrInvalidInput
		}
		expected = pgtype.Timestamptz{Time: parsed, Valid: true}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result CSVMappingPreferenceResult
	err = appdb.WithAuditTx(ctx, s.pool, actor.ID, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		account, err := q.LockCSVMappingPreferenceUser(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPermissionDenied
		}
		if err != nil {
			return err
		}
		if account.Status != "active" || account.Builtin || account.DeletedAt.Valid {
			return ErrPermissionDenied
		}
		snapshot, err := permission.ResolveForAccountLockedIn(ctx, tx, s.permissions, actor.ID, "")
		if err != nil {
			return err
		}
		if err = csvMappingAuthority(snapshot, input.Config); err != nil {
			return err
		}
		row, err := q.LockUserCSVMappingPreference(ctx, id)
		exists := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !recovering && (expected.Valid != exists || expected.Valid && (expected.Time.Nanosecond()%1000 != 0 || !expected.Time.Equal(row.UpdatedAt.Time))) {
			return ErrPreferencesConflict
		}
		current := csvMappingPreferenceResult(row)
		if recovering {
			input.Config = current.Preference.Config
			expected = row.UpdatedAt
		}
		if !recovering && reflect.DeepEqual(current.Preference.Config, input.Config) {
			result = current
			return nil
		}
		params := sqlc.SaveUserCSVMappingPreferenceParams{UserID: id, ExpectedUpdatedAt: expected}
		if input.Config != nil {
			params.ColumnCount = pgtype.Int2{Int16: input.Config.ColumnCount, Valid: true}
			values := csvMappingPositions(input.Config)
			destinations := [8]*pgtype.Int2{&params.Target, &params.Title, &params.Tags, &params.CustomSlug, &params.RedirectMode, &params.ExpiresAt, &params.MaxVisits, &params.IntermediateDelaySeconds}
			for i, index := range values {
				if index != nil {
					*destinations[i] = pgtype.Int2{Int16: *index, Valid: true}
				}
			}
		}
		saved, err := q.SaveUserCSVMappingPreference(ctx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPreferencesConflict
		}
		if err != nil {
			return err
		}
		if err = q.CreateUserCSVMappingPreferenceAudit(ctx, sqlc.CreateUserCSVMappingPreferenceAuditParams{ActorID: id, ResourceID: actor.ID}); err != nil {
			return err
		}
		result = csvMappingPreferenceResult(saved)
		return nil
	})
	if err != nil {
		return CSVMappingPreferenceResult{}, err
	}
	return result, nil
}

func csvMappingPreferenceResult(row sqlc.UserCsvMappingPreference) CSVMappingPreferenceResult {
	var result CSVMappingPreferenceResult
	if row.ColumnCount.Valid {
		config := &CSVMappingConfig{SchemaVersion: row.SchemaVersion, ColumnCount: row.ColumnCount.Int16}
		source := [8]pgtype.Int2{row.Target, row.Title, row.Tags, row.CustomSlug, row.RedirectMode, row.ExpiresAt, row.MaxVisits, row.IntermediateDelaySeconds}
		config.Columns.Target = row.Target.Int16
		destinations := [7]**int16{&config.Columns.Title, &config.Columns.Tags, &config.Columns.CustomSlug, &config.Columns.RedirectMode, &config.Columns.ExpiresAt, &config.Columns.MaxVisits, &config.Columns.IntermediateDelaySeconds}
		for i, destination := range destinations {
			if source[i+1].Valid {
				value := source[i+1].Int16
				*destination = &value
			}
		}
		result.Preference.Config = config
	}
	if row.UpdatedAt.Valid {
		version := row.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
		result.Preference.UpdatedAt = &version
	}
	return result
}
