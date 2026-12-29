package user_test

import (
	"encoding/json"
	"testing"

	"github.com/TomyJan/MoeURL/internal/user"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestUserListKeepsOIDCGroupSourcesSeparateFromManualMemberships verifies source
// deduplication and preserves automatic grants across a manual replacement.
func TestUserListKeepsOIDCGroupSourcesSeparateFromManualMemberships(t *testing.T) {
	pool, service, actor, target := groupFixture(t)
	ctx := t.Context()
	manual, mapped := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{manual, mapped} {
		_, err := pool.Exec(ctx, `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values($1,$2,$2,'[]',false,now(),now())`, id, id.String())
		require.NoError(t, err)
	}
	_, err := pool.Exec(ctx, `insert into app_user_group_membership(user_id,user_group_id) values($1,$2)`, target, manual)
	require.NoError(t, err)
	providers := []uuid.UUID{uuid.New(), uuid.New()}
	for _, id := range providers {
		mapping := `{"enabled":true,"claimName":"groups","mappings":[{"externalValue":"staff","groupKey":"` + mapped.String() + `"}]}`
		_, err := pool.Exec(ctx, `insert into oidc_provider(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at,group_mapping) values($1,$2,'Company','https://id.example.com','client',decode('01','hex'),'https://id.example.com/auth','https://id.example.com/token','https://id.example.com/jwks','["example.com"]',true,now(),now(),$3::jsonb)`, id, id.String(), mapping)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `insert into external_identity(provider_id,subject,user_id,created_at,last_login_at) values($1,'private-subject',$2,now(),now())`, id, target)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `insert into oidc_identity_group_membership(provider_id,subject,user_group_id) values($1,'private-subject',$2)`, id, mapped)
		require.NoError(t, err)
	}
	read := func() map[string]json.RawMessage {
		t.Helper()
		result, err := service.List(ctx, actor, user.ListInput{})
		require.NoError(t, err)
		for _, item := range result.Items {
			if item.ID == target {
				body, err := json.Marshal(item)
				require.NoError(t, err)
				require.NotContains(t, string(body), "private-subject")
				var fields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(body, &fields))
				return fields
			}
		}
		t.Fatal("target account missing from user list")
		return nil
	}
	fields := read()
	require.JSONEq(t, `[{"key":"`+manual.String()+`","name":"`+manual.String()+`"}]`, string(fields["supplementalGroups"]))
	require.JSONEq(t, `[{"key":"`+mapped.String()+`","name":"`+mapped.String()+`"}]`, string(fields["oidcSupplementalGroups"]), "two providers granting one group must produce one read-only summary")
	_, err = service.UpdateGroupMemberships(ctx, actor, user.UpdateGroupMembershipsInput{ID: target, GroupKeys: []string{}, ExpectedUpdatedAt: groupVersion(t, pool, target)})
	require.NoError(t, err)
	fields = read()
	require.JSONEq(t, `[]`, string(fields["supplementalGroups"]))
	require.NotEmpty(t, fields["oidcSupplementalGroups"], "manual replacement must preserve provider-managed groups")
	for _, id := range providers {
		_, err = pool.Exec(ctx, `update oidc_provider set enabled=false where id=$1`, id)
		require.NoError(t, err)
	}
	fields = read()
	require.Empty(t, fields["oidcSupplementalGroups"], "disabled sources must stop appearing as effective grants")
}
