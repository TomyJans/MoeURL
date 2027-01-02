package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/loginpolicy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIdentityLinkDirectoryCanUnlinkContract(t *testing.T) {
	for _, tc := range []struct {
		name, mutation                               string
		canUnlink, canLink, password, reauthenticate bool
	}{
		{"local fallback", "", true, true, true, false},
		{"local disabled", `update system_setting set value='false' where key='auth.local_login_enabled'`, false, true, true, false},
		{"pure OIDC", `update app_user set password_hash=null`, false, true, false, false},
		{"unsupported hash", `update app_user set password_hash='unsupported'`, false, false, false, false},
		{"blank username", `update app_user set username='   '`, false, true, true, false},
		{"noncanonical username", `update app_user set username=' local '`, false, true, true, false},
		{"provider disabled", `update oidc_provider set enabled=false`, true, true, true, false},
		{"provider secret unavailable", `update oidc_provider set client_secret_ciphertext='broken'`, true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newIdentityUnlinkFixture(t)
			if tc.mutation != "" {
				_, err := f.pool.Exec(t.Context(), tc.mutation)
				require.NoError(t, err)
			}
			list, err := f.service.List(t.Context(), f.sessionID, f.userID)
			require.NoError(t, err)
			data, err := json.Marshal(list)
			require.NoError(t, err)
			var dto map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(data, &dto))
			require.Contains(t, dto, "canUnlink")
			require.JSONEq(t, map[bool]string{true: "true", false: "false"}[tc.canUnlink], string(dto["canUnlink"]))
			require.Equal(t, tc.canLink, list.CanLink)
			require.Equal(t, tc.password, list.RequiresPassword)
			require.Equal(t, tc.reauthenticate, list.ReauthenticationRequired)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessionID})
			r.Header.Set("X-MoeURL-Expected-User-ID", f.userID)
			w := httptest.NewRecorder()
			NewIdentityLinkHandler(f.service, false, nil).List(w, r)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Empty(t, w.Result().Cookies())
			var response struct {
				Code int
				Data map[string]json.RawMessage
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			require.Zero(t, response.Code)
			require.Len(t, response.Data, 5)
			require.Equal(t, string(dto["canUnlink"]), string(response.Data["canUnlink"]))
			var providers []map[string]any
			require.NoError(t, json.Unmarshal(response.Data["providers"], &providers))
			require.Len(t, providers, 1)
			require.Len(t, providers[0], 4)
		})
	}
}

func TestIdentityLinkDirectoryCanUnlinkRejectsInvalidActor(t *testing.T) {
	for _, tc := range []struct {
		name, mutation    string
		missing, mismatch bool
		want              error
		status, code      int
	}{
		{"guest", `update user_group set key='guest' where key='user'`, false, false, auth.ErrInvalidSession, 401, 110101},
		{"disabled", `update app_user set status='disabled'`, false, false, auth.ErrInvalidSession, 401, 110101},
		{"revoked session", `update session set revoked_at=clock_timestamp()`, false, false, auth.ErrInvalidSession, 401, 110101},
		{"missing session", "", true, false, auth.ErrInvalidSession, 401, 110101},
		{"other expected owner", "", false, true, ErrPermissionDenied, 200, 120001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newIdentityUnlinkFixture(t)
			if tc.mutation != "" {
				_, err := f.pool.Exec(t.Context(), tc.mutation)
				require.NoError(t, err)
			}
			session, owner := f.sessionID, f.userID
			if tc.missing {
				session = "missing"
			}
			if tc.mismatch {
				owner = uuid.NewString()
			}
			list, err := f.service.List(t.Context(), session, owner)
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, IdentityLinkList{}, list)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session})
			r.Header.Set("X-MoeURL-Expected-User-ID", owner)
			w := httptest.NewRecorder()
			NewIdentityLinkHandler(f.service, false, nil).List(w, r)
			require.Equal(t, tc.status, w.Code)
			var response struct {
				Code int
				Data json.RawMessage
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			require.Equal(t, tc.code, response.Code)
			require.NotContains(t, string(response.Data), "canUnlink")
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Empty(t, w.Result().Cookies())
		})
	}
}

type identityDirectoryPolicyFailure struct{ err error }

func (p identityDirectoryPolicyFailure) LocalLoginEnabled(context.Context) (bool, error) {
	return true, p.err
}

func TestIdentityLinkDirectoryCanUnlinkFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name, mutation                              string
		missingPolicy, policyFailure, lookupFailure bool
		want                                        error
	}{
		{name: "missing policy row", mutation: `delete from system_setting where key='auth.local_login_enabled'`, want: loginpolicy.ErrInvalidPolicy},
		{name: "invalid policy value", mutation: `update system_setting set value='null' where key='auth.local_login_enabled'`, want: loginpolicy.ErrInvalidPolicy},
		{name: "missing dependency", missingPolicy: true, want: ErrRuntimeUnavailable},
		{name: "policy infrastructure failure", policyFailure: true},
		{name: "username lookup infrastructure failure", lookupFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newIdentityUnlinkFixture(t)
			fault := errors.New("private directory database failure")
			want := tc.want
			if want == nil {
				want = fault
			}
			if tc.mutation != "" {
				_, err := f.pool.Exec(t.Context(), tc.mutation)
				require.NoError(t, err)
			}
			if tc.missingPolicy {
				f.service.unlinkPolicy = nil
			}
			if tc.policyFailure {
				f.service.unlinkPolicy = identityDirectoryPolicyFailure{fault}
			}
			if tc.lookupFailure {
				f.service.database = &linkFaultDB{identityLinkDatabase: f.pool, pattern: "GetAuthUserByUsername", err: fault}
			}
			list, err := f.service.List(t.Context(), f.sessionID, f.userID)
			require.ErrorIs(t, err, want)
			require.Equal(t, IdentityLinkList{}, list)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessionID})
			r.Header.Set("X-MoeURL-Expected-User-ID", f.userID)
			w := httptest.NewRecorder()
			NewIdentityLinkHandler(f.service, false, nil).List(w, r)
			if tc.missingPolicy {
				require.Equal(t, 200, w.Code)
				require.Contains(t, w.Body.String(), `"code":340104`)
			} else {
				require.Equal(t, 500, w.Code)
				require.Contains(t, w.Body.String(), `"code":900000`)
			}
			require.NotContains(t, w.Body.String(), fault.Error())
			require.NotContains(t, w.Body.String(), "canUnlink")
			require.Empty(t, w.Result().Cookies())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}
}

func TestIdentityLinkDirectoryCanUnlinkWithoutProviderRuntime(t *testing.T) {
	f, _ := newIdentityUnlinkFixture(t)
	f.service.secrets = nil
	f.service.protocol = nil
	f.service.publicBaseURL = ""
	list, err := f.service.List(t.Context(), f.sessionID, f.userID)
	require.NoError(t, err)
	require.False(t, list.CanUnlink)
	require.False(t, list.CanLink)
	require.True(t, list.RequiresPassword)
	require.False(t, list.Providers[0].Available)
}

// A username may change between the exact-session projection and login lookup.
type identityDirectoryUsernameChange struct {
	identityLinkDatabase
	userID, mutation string
	done             bool
}

func (d *identityDirectoryUsernameChange) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if !d.done && strings.Contains(query, "GetAuthUserByUsername") {
		d.done = true
		if _, err := d.identityLinkDatabase.Exec(ctx, d.mutation, d.userID); err != nil {
			return linkErrorRow{err}
		}
	}
	return d.identityLinkDatabase.QueryRow(ctx, query, args...)
}

func TestIdentityLinkDirectoryCanUnlinkRechecksLoginOwner(t *testing.T) {
	for _, tc := range []struct{ name, mutation string }{
		{"username no longer resolves", `update app_user set username='renamed-'||username where id=$1`},
		{"username resolves another account", `with renamed as (update app_user set username='renamed-'||username where id=$1 returning username,group_id,password_hash) insert into app_user(id,username,nickname,password_hash,group_id,status,builtin,created_at,updated_at) select gen_random_uuid(),substring(username from 9),'Other',password_hash,group_id,'active',false,now(),now() from renamed`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newIdentityUnlinkFixture(t)
			f.service.database = &identityDirectoryUsernameChange{identityLinkDatabase: f.pool, userID: f.userID, mutation: tc.mutation}
			list, err := f.service.List(t.Context(), f.sessionID, f.userID)
			require.NoError(t, err)
			require.False(t, list.CanUnlink)
			require.True(t, list.CanLink)
			require.True(t, list.RequiresPassword)
		})
	}
}
