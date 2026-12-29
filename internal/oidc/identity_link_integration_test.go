package oidc

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"github.com/stretchr/testify/assert"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/stretchr/testify/require"
)

// Signed group claims are verified by the existing protocol while linking leaves all membership untouched.
func TestIdentityLinkSignedProtocolDoesNotApplyMapping(t *testing.T) {
	for _, groups := range []any{[]string{"staff"}, "staff", map[string]string{"invalid": "shape"}} {
		t.Run("claim", func(t *testing.T) {
			f := newIdentityLinkFixture(t)
			configureIdentityLinkGroupMapping(t, f, "staff")
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			require.NoError(t, err)
			var nonce, challenge string
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/token":
					assert.NoError(t, r.ParseForm())
					assert.Equal(t, "https://links.example.com/api/v1/account/oidc/company/link/callback", r.Form.Get("redirect_uri"))
					assert.NotEmpty(t, r.Form.Get("code_verifier"))
					assert.NotEmpty(t, challenge)
					verifierHash := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
					assert.Equal(t, challenge, base64.RawURLEncoding.EncodeToString(verifierHash[:]))
					signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "link-key"))
					assert.NoError(t, err)
					token, err := jwt.Signed(signer).Claims(map[string]any{"iss": server.URL, "aud": "client", "sub": "signed-subject", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Add(-time.Minute).Unix(), "nonce": nonce, "email": "person@example.com", "email_verified": true, "groups": groups}).Serialize()
					assert.NoError(t, err)
					assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"access_token": "unused-token", "token_type": "Bearer", "id_token": token}))
				case "/jwks":
					assert.NoError(t, json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "link-key", Algorithm: string(jose.RS256), Use: "sig"}}}))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			_, err = f.pool.Exec(t.Context(), `update oidc_provider set issuer_url=$1,authorization_endpoint=$1||'/authorize',token_endpoint=$1||'/token',jwks_uri=$1||'/jwks',updated_at=clock_timestamp()`, server.URL)
			require.NoError(t, err)
			f.service.allowInsecureLoopback = true
			f.service.protocol = NewStandardProtocol(server.Client())
			before := linkSnapshot(t, f.pool)
			start, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", " raw password ")
			require.NoError(t, err)
			location, err := url.Parse(start.AuthorizationURL)
			require.NoError(t, err)
			nonce = location.Query().Get("nonce")
			challenge = location.Query().Get("code_challenge")
			require.Equal(t, "S256", location.Query().Get("code_challenge_method"))
			err = f.service.Callback(t.Context(), f.sessionID, "company", "signed-code", location.Query().Get("state"), start.BrowserBinding)
			if _, invalid := groups.(map[string]string); !invalid {
				require.NoError(t, err)
				require.Equal(t, 1, f.count(t, "external_identity"))
				require.Equal(t, 1, f.count(t, "audit_log"))
			} else {
				require.ErrorIs(t, err, ErrLoginFailed)
				require.Zero(t, f.count(t, "external_identity"))
				require.Zero(t, f.count(t, "audit_log"))
			}
			require.Equal(t, before, linkSnapshot(t, f.pool))
			require.Zero(t, f.count(t, "oidc_identity_group_membership"))
		})
	}
}
func TestIdentityLinkPasswordFailureWindowSharedWithLoginAndChange(t *testing.T) {
	f := newIdentityLinkFixture(t)
	service := f.service.passwords.(*auth.Service)
	var username string
	require.NoError(t, f.pool.QueryRow(t.Context(), `select username from app_user where id=$1`, f.userID).Scan(&username))
	for range auth.LoginFailureThreshold - 1 {
		_, err := service.Login(t.Context(), auth.LoginInput{Username: username, Password: "wrong"})
		require.ErrorIs(t, err, auth.ErrInvalidCredentials)
	}
	_, err := f.service.Start(t.Context(), f.sessionID, f.userID, "company", "wrong")
	require.ErrorIs(t, err, auth.ErrLoginRateLimited)
	_, err = service.Login(t.Context(), auth.LoginInput{Username: username, Password: " raw password "})
	require.ErrorIs(t, err, auth.ErrLoginRateLimited)
	require.ErrorIs(t, service.ChangePassword(t.Context(), f.sessionID, auth.ChangePasswordInput{CurrentPassword: " raw password ", NewPassword: "new-password"}), auth.ErrLoginRateLimited)
	require.Zero(t, f.count(t, "oidc_identity_link_attempt"))
}
