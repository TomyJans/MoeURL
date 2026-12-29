package usergroup

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestGroupDirectoryExplainsOIDCMappingDeletionReferences covers configured
// targets that block deletion even when their source grants no effective members.
func TestGroupDirectoryExplainsOIDCMappingDeletionReferences(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled provider", true: "disabled mapping"}[enabled], func(t *testing.T) {
			reader, pool, actor, _ := permissionWriterFixture(t)
			writer := NewCustomService(pool)
			created, err := writer.Create(t.Context(), actor, CreateCustomGroupInput{Name: "Mapped group"})
			require.NoError(t, err)
			providerID := uuid.New()
			mapping, err := json.Marshal(map[string]any{"enabled": !enabled, "claimName": "groups", "mappings": []map[string]string{{"externalValue": "staff", "groupKey": created.Group.Key}}})
			require.NoError(t, err)
			_, err = pool.Exec(t.Context(), `insert into oidc_provider(id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at,group_mapping) values($1,$2,'Company','https://id.example.com','client',decode('01','hex'),'https://id.example.com/auth','https://id.example.com/token','https://id.example.com/jwks','["example.com"]',$3,now(),now(),$4::jsonb)`, providerID, providerID.String(), enabled, mapping)
			require.NoError(t, err)
			listed, err := reader.List(t.Context(), actor)
			require.NoError(t, err)
			found := false
			for _, group := range listed.Groups {
				if group.Key != created.Group.Key {
					continue
				}
				found = true
				require.Zero(t, group.MemberCount)
				body, err := json.Marshal(group)
				require.NoError(t, err)
				var fields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(body, &fields))
				require.Equal(t, "1", string(fields["oidcMappingReferenceCount"]))
			}
			require.True(t, found, "mapped group must be present in the directory")
			_, err = writer.Delete(t.Context(), actor, DeleteCustomGroupInput{GroupKey: created.Group.Key, ExpectedUpdatedAt: created.Group.UpdatedAt})
			require.EqualError(t, err, "user group is referenced by OIDC mapping")
			response := httptest.NewRecorder()
			NewCustomHandler(writer, nil).writeError(response, httptest.NewRequest(http.MethodPost, "/", nil), err)
			require.Equal(t, http.StatusOK, response.Code)
			require.Equal(t, 300207, decodeHandlerEnvelope(t, response).Code)
			_, err = pool.Exec(t.Context(), `update oidc_provider set group_mapping='{"enabled":false,"claimName":"","mappings":[]}'::jsonb where id=$1`, providerID)
			require.NoError(t, err)
			_, err = writer.Delete(t.Context(), actor, DeleteCustomGroupInput{GroupKey: created.Group.Key, ExpectedUpdatedAt: created.Group.UpdatedAt})
			require.NoError(t, err)
		})
	}
}
