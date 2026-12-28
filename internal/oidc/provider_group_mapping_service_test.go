package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/google/uuid"
)

// TestProviderGroupMappingUpdateValidation verifies invalid configurations and
// unavailable target validation cannot mutate the provider or initiate discovery.
func TestProviderGroupMappingUpdateValidation(t *testing.T) {
	validationErr := errors.New("mapping target lookup unavailable")
	for _, test := range []struct {
		name       string
		mapping    GroupMappingConfig
		valid      bool
		lookupErr  error
		want       error
		wantChecks int
	}{
		{name: "invalid claim configuration", mapping: GroupMappingConfig{Enabled: true}, want: ErrInvalidInput},
		{name: "target lookup failure", mapping: providerTestMapping(), lookupErr: validationErr, want: validationErr, wantChecks: 1},
		{name: "missing custom target", mapping: providerTestMapping(), want: ErrInvalidInput, wantChecks: 1},
		{name: "valid custom target", mapping: providerTestMapping(), valid: true, wantChecks: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := testProviderRow()
			store := &providerStoreStub{provider: row, mappingTargetsValid: test.valid, mappingValidationErr: test.lookupErr}
			discoverer := &discovererStub{metadata: testDiscoveryMetadata()}
			service := newProviderService(store, permission.NewService(), discoverer, testSecretBox(t), "https://links.example.com", false)
			_, err := service.Update(t.Context(), adminActor(), UpdateProviderInput{
				ID: uuidString(row.ID), DisplayName: row.DisplayName, IssuerURL: row.IssuerUrl, ClientID: row.ClientID,
				ClientSecret: SecretChange{Mode: SecretPreserve}, AllowedEmailDomains: []string{"example.com"}, Enabled: true,
				ExpectedUpdatedAt: row.UpdatedAt.Time.Format(time.RFC3339Nano), GroupMapping: test.mapping,
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("update error = %v, want %v", err, test.want)
			}
			if store.mappingValidationCalls != test.wantChecks || discoverer.issuer != "" {
				t.Fatalf("validation calls = %d, discovery issuer = %q", store.mappingValidationCalls, discoverer.issuer)
			}
			if test.want != nil {
				if store.updated.ID.Valid {
					t.Fatal("rejected mapping reached provider persistence")
				}
				return
			}
			var persisted GroupMappingConfig
			if err := json.Unmarshal(store.updated.GroupMapping, &persisted); err != nil {
				t.Fatalf("decode persisted mapping: %v", err)
			}
			if !reflect.DeepEqual(persisted, test.mapping) {
				t.Fatalf("persisted mapping = %#v, want %#v", persisted, test.mapping)
			}
		})
	}
}

// TestProviderGroupMappingRequiresTargetValidator verifies a store without the
// optional target lookup can only accept configurations with no mappings.
func TestProviderGroupMappingRequiresTargetValidator(t *testing.T) {
	store := struct{ providerStore }{providerStore: &providerStoreStub{}}
	service := newProviderService(store, permission.NewService(), &discovererStub{}, testSecretBox(t), "https://links.example.com", false)
	if err := service.validateGroupMappingTargets(t.Context(), providerTestMapping()); !errors.Is(err, ErrRuntimeUnavailable) {
		t.Fatalf("missing target validator error = %v", err)
	}
	if err := service.validateGroupMappingTargets(t.Context(), GroupMappingConfig{}); err != nil {
		t.Fatalf("empty mapping needs target validator: %v", err)
	}
}

// TestProviderGroupMappingRejectsCorruptPersistedConfiguration verifies list
// responses cannot expose malformed or semantically invalid database mappings.
func TestProviderGroupMappingRejectsCorruptPersistedConfiguration(t *testing.T) {
	for _, raw := range []string{`{`, `{"enabled":true,"claimName":"","mappings":[]}`} {
		t.Run(raw, func(t *testing.T) {
			row := testProviderRow()
			row.GroupMapping = []byte(raw)
			service := newProviderService(&providerStoreStub{providers: []sqlc.OidcProvider{row}}, permission.NewService(), nil, nil, "https://links.example.com", false)
			listed, err := service.List(t.Context(), adminActor())
			if err == nil || len(listed.Providers) != 0 {
				t.Fatalf("corrupt mapping result = %#v, error = %v", listed, err)
			}
		})
	}
}

// TestProviderGroupMappingTransactionalTargetValidation exercises the production
// adapter with real custom, builtin, missing and unavailable database targets.
func TestProviderGroupMappingTransactionalTargetValidation(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `insert into user_group (id, key, name, permissions, builtin, created_at, updated_at) values ($1, $2, 'Mapping target', '[]'::jsonb, false, now(), now())`, id, id.String()); err != nil {
		t.Fatalf("seed mapping target: %v", err)
	}
	store := &transactionalProviderStore{Queries: sqlc.New(pool), pool: pool}
	for _, test := range []struct {
		name string
		keys []string
		want bool
	}{
		{name: "custom group", keys: []string{id.String()}, want: true},
		{name: "shared custom group", keys: []string{id.String(), id.String()}, want: true},
		{name: "builtin group", keys: []string{permission.GroupUser}},
		{name: "missing custom group", keys: []string{uuid.NewString()}},
	} {
		t.Run(test.name, func(t *testing.T) {
			valid, err := store.ValidateOIDCGroupMappingTargets(t.Context(), test.keys)
			if err != nil || valid != test.want {
				t.Fatalf("target validation = %v, %v, want %v", valid, err, test.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if valid, err := store.ValidateOIDCGroupMappingTargets(ctx, []string{id.String()}); valid || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled target validation = %v, %v", valid, err)
	}
}

// providerTestMapping returns a valid provider mapping to a canonical custom group.
func providerTestMapping() GroupMappingConfig {
	return GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: "staff", GroupKey: uuid.NewString()}}}
}
