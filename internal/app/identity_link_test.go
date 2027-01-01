package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/oidc"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Production New must wire linking for existing admins even when new local login is disabled.
func TestNewIdentityLinkUsesExistingAccountWithLocalLoginDisabled(t *testing.T) {
	initial := newTestApplication(t)
	require.NoError(t, initial.Shutdown(context.Background()))
	cfg := initial.config
	cfg.PublicBaseURL = "https://links.example.com"
	cfg.OIDCEncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	application, err := New(t.Context(), cfg, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, application.Shutdown(context.Background())) })
	box, err := oidc.NewSecretBox(cfg.OIDCEncryptionKey)
	require.NoError(t, err)
	id := uuid.NewString()
	secret, err := box.Seal("provider-secret", id, []byte("secret"))
	require.NoError(t, err)
	_, err = application.pool.Exec(t.Context(), `insert into oidc_provider (id,key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,created_at,updated_at) values($1,'company','Company','https://id.example.com','client',$2,'https://id.example.com/authorize','https://id.example.com/token','https://id.example.com/jwks','["example.com"]',true,now(),now());`, id, secret)
	require.NoError(t, err)
	_, err = application.pool.Exec(t.Context(), `update system_setting set value='false'::jsonb where key='auth.local_login_enabled'`)
	require.NoError(t, err)
	var actor string
	require.NoError(t, application.pool.QueryRow(t.Context(), `select id::text from app_user where username='admin'`).Scan(&actor))
	session, err := auth.NewSessionService(application.pool, time.Hour).Create(t.Context(), actor)
	require.NoError(t, err)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session.ID})
		r.Header.Set("X-MoeURL-Expected-User-ID", actor)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", cfg.PublicBaseURL)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		application.server.Handler.ServeHTTP(w, r)
		return w
	}
	directory := call("GET", "/api/v1/account/oidc/identities", "")
	require.Equal(t, 200, directory.Code)
	require.Contains(t, directory.Body.String(), `"canLink":true`)
	start := call("POST", "/api/v1/account/oidc/company/link/start", `{"currentPassword":"secure-password"}`)
	var result struct {
		Code int
		Data map[string]any
	}
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &result))
	require.Zero(t, result.Code, start.Body.String())
	require.Len(t, result.Data, 2)
	require.Contains(t, result.Data["authorizationUrl"], "%2Faccount%2Foidc%2Fcompany%2Flink%2Fcallback")
	require.Len(t, start.Result().Cookies(), 1)
}
