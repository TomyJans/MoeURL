package db_test

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestOIDCGroupMappingMigrationRollbackGuards(t *testing.T) {
	ctx := t.Context()
	database := migrationTestDatabase(t, ctx)
	dir := filepath.Join("..", "..", "migrations")
	require.NoError(t, goose.UpTo(database, dir, 51))
	insertUserGroups(t, ctx, database)
	require.NoError(t, goose.UpTo(database, dir, 52))
	assertAuditTrigger := func(hasMapping bool) {
		t.Helper()
		var definition string
		require.NoError(t, database.QueryRowContext(ctx, `select pg_get_triggerdef(oid) from pg_trigger where tgname='oidc_provider_audit' and tgrelid='oidc_provider'::regclass`).Scan(&definition))
		if hasMapping {
			require.Contains(t, definition, ",group_mapping'")
		} else {
			require.NotContains(t, definition, "group_mapping")
		}
	}
	assertAuditTrigger(true)

	const defaultMapping = `{"enabled":false,"claimName":"","mappings":[]}`
	const defaultProviderID = "00000000-0000-4000-8000-000000000950"
	_, err := database.ExecContext(ctx, `
		insert into oidc_provider
			(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at)
		values ($1,'default-idp','Default IdP','https://default-idp.example.com','client',decode('01','hex'),
			'https://default-idp.example.com/auth','https://default-idp.example.com/token','https://default-idp.example.com/jwks',
			'["example.com"]'::jsonb,true,now(),now())
	`, defaultProviderID)
	require.NoError(t, err)
	var storedMapping string
	require.NoError(t, database.QueryRowContext(ctx, `select group_mapping::text from oidc_provider where id=$1`, defaultProviderID).Scan(&storedMapping))
	require.JSONEq(t, defaultMapping, storedMapping)
	require.NoError(t, goose.DownTo(database, dir, 51), "an unused group-mapping migration must be rollback-safe")
	assertAuditTrigger(false)
	var mappingColumnExists bool
	require.NoError(t, database.QueryRowContext(ctx, `
		select exists (
			select 1 from information_schema.columns
			where table_schema = 'public' and table_name = 'oidc_provider' and column_name = 'group_mapping'
		)
	`).Scan(&mappingColumnExists))
	require.False(t, mappingColumnExists)
	require.NoError(t, goose.UpTo(database, dir, 52), "the empty rollback must be repeatable")
	assertAuditTrigger(true)

	const providerID = "00000000-0000-4000-8000-000000000951"
	const groupID = "00000000-0000-4000-8000-000000000952"
	const userID = "00000000-0000-0000-0000-000000000201"
	const mapping = `{"enabled":true,"claimName":"groups","mappings":[{"externalValue":"engineering","groupKey":"00000000-0000-4000-8000-000000000952"}]}`
	_, err = database.ExecContext(ctx, `
		insert into user_group (id,key,name,description,permissions,builtin,created_at,updated_at)
		values ($1,$2,'Engineering','', '[]'::jsonb,false,now(),now())
	`, groupID, groupID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `
		insert into oidc_provider
			(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at,group_mapping)
		values ($1,'test-idp','Test IdP','https://idp.example.com','client',decode('01','hex'),
			'https://idp.example.com/auth','https://idp.example.com/token','https://idp.example.com/jwks',
			'["example.com"]'::jsonb,true,now(),now(),$2::jsonb)
	`, providerID, mapping)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `
		insert into external_identity (provider_id,subject,user_id,created_at,last_login_at)
		values ($1,'subject-1',$2,now(),now())
	`, providerID, userID)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `
		insert into oidc_identity_group_membership (provider_id,subject,user_group_id)
		values ($1,'subject-1',$2)
	`, providerID, groupID)
	require.NoError(t, err)

	var effectiveMembershipCount int
	require.NoError(t, database.QueryRowContext(ctx, `select count(*) from app_user_effective_supplemental_group where user_id=$1 and user_group_id=$2`, userID, groupID).Scan(&effectiveMembershipCount))
	require.Equal(t, 1, effectiveMembershipCount, "the effective-group view must expose the mapped OIDC membership")

	err = goose.DownTo(database, dir, 51)
	require.ErrorContains(t, err, "derived memberships exist")
	var membershipCount int
	require.NoError(t, database.QueryRowContext(ctx, `select count(*) from oidc_identity_group_membership where provider_id=$1`, providerID).Scan(&membershipCount))
	require.Equal(t, 1, membershipCount, "a guarded rollback must preserve derived memberships")
	version, err := goose.GetDBVersion(database)
	require.NoError(t, err)
	require.EqualValues(t, 52, version, "a rejected rollback must keep the migration applied")

	_, err = database.ExecContext(ctx, `delete from oidc_identity_group_membership where provider_id=$1`, providerID)
	require.NoError(t, err)
	err = goose.DownTo(database, dir, 51)
	require.ErrorContains(t, err, "non-default mapping configuration exists")
	var targetCount int
	require.NoError(t, database.QueryRowContext(ctx, `select count(*) from oidc_provider_group_mapping_target where provider_id=$1`, providerID).Scan(&targetCount))
	require.Equal(t, 1, targetCount, "a configuration-guarded rollback must preserve target rows")

	_, err = database.ExecContext(ctx, `update oidc_provider set group_mapping=$2::jsonb where id=$1`, providerID, defaultMapping)
	require.NoError(t, err)
	require.NoError(t, goose.DownTo(database, dir, 51), "clearing derived state and restoring the default configuration must allow rollback")
	require.NoError(t, goose.UpTo(database, dir, 52), "the migration must remain retryable after a successful rollback")
	assertAuditTrigger(true)
}
