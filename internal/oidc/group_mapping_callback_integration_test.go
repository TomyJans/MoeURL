package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
)

// TestOIDCCallbackSynchronizesVerifiedGroupClaimIntoResolvedPermissions proves
// that a signed ID Token claim flows through the real callback and database
// resolver before affecting the permissions returned for the local account.
func TestOIDCCallbackSynchronizesVerifiedGroupClaimIntoResolvedPermissions(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	seedOIDCIdentityTestCatalog(t, pool)
	box := testSecretBox(t)
	provider := identityTestProvider(t, pool)
	providerSecret, err := box.Seal(providerSecretPurpose, uuidString(provider.ID), []byte("integration-client-secret"))
	if err != nil {
		t.Fatalf("seal integration provider secret: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `update oidc_provider set client_secret_ciphertext = $2 where id = $1`, provider.ID, providerSecret); err != nil {
		t.Fatalf("persist integration provider secret: %v", err)
	}
	groupID := uuid.New()
	groupKey := uuid.New()
	if _, err := pool.Exec(t.Context(), `insert into user_group (id, key, name, permissions, builtin, created_at, updated_at) values ($1, $2, 'Mapped Support', '["short_link:use_intermediate"]', false, now(), now())`, groupID, groupKey.String()); err != nil {
		t.Fatalf("seed mapped group: %v", err)
	}
	provider.GroupMapping = GroupMappingConfig{
		Enabled: true, ClaimName: "groups",
		Mappings: []GroupMappingRule{{ExternalValue: "support", GroupKey: groupKey.String()}},
	}
	mappingJSON, err := json.Marshal(provider.GroupMapping)
	if err != nil {
		t.Fatalf("marshal group mapping: %v", err)
	}

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate test IdP signing key: %v", err)
	}
	const keyID = "group-mapping-test-key"
	var issuedNonce string
	var tokenRequestVerified bool
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse token request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			tokenRequestVerified = r.Form.Get("grant_type") == "authorization_code" &&
				r.Form.Get("code") == "integration-code" &&
				r.Form.Get("code_verifier") != "" &&
				r.Form.Get("redirect_uri") == "https://links.example.com/api/v1/auth/oidc/company/callback"
			signer, signErr := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: privateKey}, &jose.SignerOptions{ExtraHeaders: map[jose.HeaderKey]any{jose.HeaderKey("kid"): keyID}})
			if signErr != nil {
				t.Errorf("create test IdP signer: %v", signErr)
				http.Error(w, "signing failure", http.StatusInternalServerError)
				return
			}
			rawIDToken, signErr := jwt.Signed(signer).Claims(map[string]any{
				"iss": server.URL, "aud": "client", "sub": "mapped-subject",
				"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Add(-time.Minute).Unix(),
				"nonce": issuedNonce, "email": "person@example.com", "email_verified": true,
				"name": "Mapped Person", "groups": []string{"support", "unknown", "support"},
			}).Serialize()
			if signErr != nil {
				t.Errorf("sign test ID token: %v", signErr)
				http.Error(w, "signing failure", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "test-access-token", "token_type": "Bearer", "id_token": rawIDToken})
		case "/jwks":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &privateKey.PublicKey, KeyID: keyID, Algorithm: string(jose.RS256), Use: "sig"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	if err := pool.QueryRow(t.Context(), `update oidc_provider set issuer_url = $2, authorization_endpoint = $3, token_endpoint = $4, jwks_uri = $5, group_mapping = $6 where id = $1 returning updated_at`,
		provider.ID, server.URL, server.URL+"/authorize", server.URL+"/token", server.URL+"/jwks", mappingJSON).Scan(&provider.UpdatedAt); err != nil {
		t.Fatalf("configure test IdP and mapping: %v", err)
	}

	sessions := &integrationSessionCreator{expiresAt: time.Now().Add(time.Hour)}
	service := newLoginService(sqlc.New(pool), NewStandardProtocol(server.Client()), NewDatabaseIdentityResolver(pool), sessions, box, "https://links.example.com", nil)
	start, err := service.Start(t.Context(), "company", "/console")
	if err != nil {
		t.Fatalf("start OIDC callback flow: %v", err)
	}
	startURL, err := url.Parse(start.Location)
	if err != nil {
		t.Fatalf("parse authorization URL: %v", err)
	}
	issuedNonce = startURL.Query().Get("nonce")
	if issuedNonce == "" || startURL.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization request omitted nonce or S256 PKCE: %s", start.Location)
	}

	callback, err := service.Callback(t.Context(), "company", "integration-code", startURL.Query().Get("state"), start.BrowserBinding)
	if err != nil {
		t.Fatalf("complete OIDC callback: %v", err)
	}
	if !tokenRequestVerified {
		t.Fatal("test IdP did not receive the expected authorization-code and PKCE request")
	}
	if callback.ReturnPath != "/console" || callback.Session.ID != "integration-session" || callback.Session.UserID == "" || sessions.userID != callback.Session.UserID {
		t.Fatalf("callback session/result = %#v, captured session user = %q", callback, sessions.userID)
	}

	var derivedMemberships int
	if err := pool.QueryRow(t.Context(), `select count(*) from oidc_identity_group_membership where provider_id = $1 and subject = $2 and user_group_id = $3`, provider.ID, "mapped-subject", groupID).Scan(&derivedMemberships); err != nil {
		t.Fatalf("read synchronized automatic membership: %v", err)
	}
	if derivedMemberships != 1 {
		t.Fatalf("automatic mapped memberships = %d, want 1", derivedMemberships)
	}

	resolved, err := auth.ReadCurrentUserIn(t.Context(), pool, callback.Session.UserID)
	if err != nil {
		t.Fatalf("resolve user through database permission resolver: %v", err)
	}
	if resolved.GroupKey != permission.GroupUser || !containsPermission(resolved.Permissions, "short_link:use_intermediate") {
		t.Fatalf("database-resolved user permissions = %#v, want user primary group and mapped supplemental permission", resolved)
	}
}

type integrationSessionCreator struct {
	userID    string
	expiresAt time.Time
}

func (creator *integrationSessionCreator) Create(_ context.Context, userID string) (auth.Session, error) {
	creator.userID = userID
	return auth.Session{ID: "integration-session", UserID: userID, ExpiresAt: creator.expiresAt}, nil
}

func containsPermission(permissions []string, want string) bool {
	for _, candidate := range permissions {
		if candidate == want {
			return true
		}
	}
	return false
}
