package http_test

import (
	"encoding/json"
	"github.com/TomyJan/MoeURL/internal/auth"
	apphttp "github.com/TomyJan/MoeURL/internal/http"
	"github.com/TomyJan/MoeURL/internal/testdb"
	"github.com/TomyJan/MoeURL/internal/user"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Exercise real routing, Cookie ownership, current permissions, envelopes, and tombstones.
func TestRouterCSVMappingPreference(t *testing.T) {
	pool := testdb.ProjectMigratedPool(t.Context(), t)
	const actor = "00000000-0000-0000-0000-000000005711"
	const other = "00000000-0000-0000-0000-000000005712"
	_, err := pool.Exec(t.Context(), `insert into user_group(id,key,name,permissions,builtin,created_at,updated_at) values('00000000-0000-0000-0000-000000005721','user','User','["short_link:create","domain:use_default"]',true,now(),now());insert into app_user(id,username,nickname,group_id,status,builtin,created_at,updated_at) values('00000000-0000-0000-0000-000000005711','csv-route','User','00000000-0000-0000-0000-000000005721','active',false,now(),now()),('00000000-0000-0000-0000-000000005712','csv-route-other','Other','00000000-0000-0000-0000-000000005721','active',false,now(),now())`)
	require.NoError(t, err)
	sessions := auth.NewSessionService(pool, time.Hour)
	session, err := sessions.Create(t.Context(), actor)
	require.NoError(t, err)
	second, err := sessions.Create(t.Context(), other)
	require.NoError(t, err)
	router := apphttp.NewRouter(apphttp.Dependencies{CurrentUser: auth.NewService(pool, time.Hour), UserCSVMappingPreference: user.NewCSVMappingPreferenceService(pool)})
	const config = `{"schemaVersion":1,"columnCount":1,"columns":{"target":0,"title":null,"tags":null,"customSlug":null,"redirectMode":null,"expiresAt":null,"maxVisits":null,"intermediateDelaySeconds":null}}`
	var version string
	request := func(method, token, owner, body string, want int) {
		t.Helper()
		path := "/api/v1/user/csv-mapping-preference"
		if method == "RECOVER" {
			method = http.MethodPost
			path += "/recover"
		} else if method == http.MethodPost {
			path += "/update"
		}
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if owner != "" {
			r.Header.Set("X-MoeURL-Expected-User-ID", owner)
		}
		if token != "" {
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var result struct {
			Code int
			Data struct{ Preference user.CSVMappingPreference }
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		require.Equal(t, want, result.Code, w.Body.String())
		if want == 0 && result.Data.Preference.UpdatedAt != nil {
			version = *result.Data.Preference.UpdatedAt
		}
	}
	request(http.MethodGet, session.ID, actor, "", 0)
	request(http.MethodGet, "", actor, "", 120001)
	request(http.MethodGet, "invalid-session", actor, "", 120001)
	request(http.MethodPost, "", actor, `{"config":`+config+`,"expectedUpdatedAt":null}`, 120001)
	request(http.MethodPost, "invalid-session", actor, `{"config":`+config+`,"expectedUpdatedAt":null}`, 120001)
	request(http.MethodGet, session.ID, "", "", 120001)
	request(http.MethodPost, session.ID, actor, `{"config":`+config+`,"expectedUpdatedAt":null}`, 0)
	require.NotEmpty(t, version)
	request(http.MethodPost, session.ID, actor, `{"config":`+config+`,"expectedUpdatedAt":null}`, 300104)
	request(http.MethodPost, second.ID, actor, `{"config":null,"expectedUpdatedAt":null}`, 120001)
	var count int
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from user_csv_mapping_preference where user_id=$1`, other).Scan(&count))
	require.Zero(t, count)
	request(http.MethodPost, session.ID, actor, `{"config":null,"expectedUpdatedAt":"`+version+`"}`, 0)
	require.NoError(t, pool.QueryRow(t.Context(), `select count(*) from user_csv_mapping_preference where user_id=$1 and column_count is null`, actor).Scan(&count))
	require.Equal(t, 1, count)
	oldVersion := version
	request("RECOVER", "", actor, "{}", 120001)
	request("RECOVER", "invalid-session", actor, "{}", 120001)
	request("RECOVER", session.ID, other, "{}", 120001)
	request("RECOVER", session.ID, actor, "{}", 0)
	require.NotEqual(t, oldVersion, version)
	request(http.MethodPost, session.ID, actor, `{"config":null,"expectedUpdatedAt":"`+oldVersion+`"}`, 300104)
	_, err = pool.Exec(t.Context(), `update user_group set permissions='[]' where key='user'`)
	require.NoError(t, err)
	request(http.MethodGet, session.ID, actor, "", 120001)
	request("RECOVER", session.ID, actor, "{}", 120001)
}
