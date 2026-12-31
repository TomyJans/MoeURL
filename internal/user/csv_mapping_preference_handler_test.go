package user_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/user"
	"github.com/stretchr/testify/require"
)

const csvValidConfig = `{"schemaVersion":1,"columnCount":8,"columns":{"target":0,"title":1,"tags":2,"customSlug":3,"redirectMode":4,"expiresAt":5,"maxVisits":6,"intermediateDelaySeconds":7}}`
const csvValidBody = `{"config":` + csvValidConfig + `,"expectedUpdatedAt":null}`
const csvActorID = "00000000-0000-0000-0000-000000000391"

type csvRequestPort struct {
	calls int
	input user.UpdateCSVMappingPreferenceInput
	err   error
}

func (p *csvRequestPort) Get(context.Context, auth.CurrentUser) (user.CSVMappingPreferenceResult, error) {
	p.calls++
	return user.CSVMappingPreferenceResult{}, p.err
}
func (p *csvRequestPort) Recover(context.Context, auth.CurrentUser) (user.CSVMappingPreferenceResult, error) {
	p.calls++
	return user.CSVMappingPreferenceResult{}, p.err
}
func (p *csvRequestPort) Update(_ context.Context, _ auth.CurrentUser, input user.UpdateCSVMappingPreferenceInput) (user.CSVMappingPreferenceResult, error) {
	p.calls++
	p.input = input
	return user.CSVMappingPreferenceResult{}, p.err
}

type csvIdentity struct{}

func (csvIdentity) ResolveCurrentUser(context.Context, string) (auth.CurrentUser, error) {
	return auth.CurrentUser{ID: csvActorID, GroupKey: "user"}, nil
}

// The raw transport must reject unknown, duplicate, missing, and noninteger metadata before storage.
func TestCSVMappingPreferenceStrictHTTP(t *testing.T) {
	port := &csvRequestPort{}
	var logs bytes.Buffer
	h := user.NewCSVMappingPreferenceHandler(port, slog.New(slog.NewJSONHandler(&logs, nil)))
	send := func(method, path, body, media string, headers []string, want int) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
		r.Header.Set("Content-Type", media)
		for _, v := range headers {
			r.Header.Add("X-MoeURL-Expected-User-ID", v)
		}
		w := httptest.NewRecorder()
		endpoint := http.HandlerFunc(h.Get)
		if method == http.MethodPost {
			endpoint = h.Update
		}
		before := port.calls
		auth.CurrentUserMiddleware(csvIdentity{})(endpoint).ServeHTTP(w, r)
		status := 200
		if want == 900000 {
			status = 500
		}
		require.Equal(t, status, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var reply struct {
			Code int
			Data json.RawMessage
			Meta map[string]any
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
		require.Equal(t, want, reply.Code, w.Body.String())
		if want == 100001 || want == 120001 {
			require.Equal(t, before, port.calls)
		}
		if want == 0 {
			require.JSONEq(t, `{"preference":{"config":null,"updatedAt":null}}`, string(reply.Data))
		}
	}
	headers := []string{csvActorID}
	const path = "/api/v1/user/csv-mapping-preference"
	send(http.MethodGet, path, "", "", headers, 0)
	send(http.MethodPost, path+"/update", csvValidBody, "application/json", headers, 0)
	require.Equal(t, csvFullConfig(), port.input.Config)
	for _, header := range [][]string{nil, {""}, {"other"}, {csvActorID, csvActorID}, {csvActorID + "," + csvActorID}} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			send(method, path, csvValidBody, "application/json", header, 120001)
		}
	}
	for _, suffix := range []string{"?", "?userId=other", "?x=%zz"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			send(method, path+suffix, csvValidBody, "application/json", headers, 100001)
		}
	}
	for _, media := range []string{"", "text/plain", "application/json; broken"} {
		send(http.MethodPost, path, csvValidBody, media, headers, 100001)
	}
	invalid := []string{"", `null`, `[]`, `{}`, `{"config":null}`, `{"expectedUpdatedAt":null}`, `{"config":null,"expectedUpdatedAt":null,}`, `{"config":null,"expectedUpdatedAt":null`, csvValidBody + `{}`, csvValidBody + `garbage`, strings.Replace(csvValidBody, `"config":`, `"userId":"other","config":`, 1), strings.Replace(csvValidBody, `"config":`, `"config":null,"config":`, 1), strings.Replace(csvValidBody, `"expectedUpdatedAt":null`, `"expectedUpdatedAt":null,"expectedUpdatedAt":null`, 1)}
	for _, object := range []string{`null`, `[]`, `1`, `"secret"`, `{}`, strings.Replace(csvValidConfig, `"schemaVersion":1,`, ``, 1), strings.Replace(csvValidConfig, `"columns":`, `"fileName":"secret","columns":`, 1), strings.Replace(csvValidConfig, `"schemaVersion":1`, `"schemaVersion":1,"schemaVersion":1`, 1), strings.Replace(csvValidConfig, `"target":0,`, ``, 1), strings.Replace(csvValidConfig, `"title":1,`, ``, 1), strings.Replace(csvValidConfig, `"target":0`, `"target":null`, 1), strings.Replace(csvValidConfig, `"target":0`, `"target":0,"tar\u0067et":0`, 1), strings.Replace(csvValidConfig, `"target":0`, `"target":0,"header":"secret"`, 1)} {
		if object != `null` {
			invalid = append(invalid, `{"config":`+object+`,"expectedUpdatedAt":null}`)
		}
	}
	fields := []string{"target", "title", "tags", "customSlug", "redirectMode", "expiresAt", "maxVisits", "intermediateDelaySeconds"}
	invalid = append(invalid, `{"config":`)
	for _, value := range []string{`1`, `true`, `[]`, `{}`} {
		invalid = append(invalid, strings.Replace(csvValidBody, `"expectedUpdatedAt":null`, `"expectedUpdatedAt":`+value, 1))
	}
	for i, field := range fields {
		if i > 0 {
			invalid = append(invalid, strings.Replace(csvValidBody, fmt.Sprintf(`,"%s":%d`, field, i), "", 1))
		}
		for _, value := range []string{`-1`, `8`, `32768`, `999999999999999999999`, `1.0`, `1e0`, `"1"`, `true`, `[]`, `{}`} {
			invalid = append(invalid, strings.Replace(csvValidBody, fmt.Sprintf(`"%s":%d`, field, i), fmt.Sprintf(`"%s":%s`, field, value), 1))
		}
		for j := i + 1; j < len(fields); j++ {
			invalid = append(invalid, strings.Replace(csvValidBody, fmt.Sprintf(`"%s":%d`, field, i), fmt.Sprintf(`"%s":%d`, field, j), 1))
		}
	}
	for _, field := range []string{"schemaVersion", "columnCount"} {
		for _, value := range []string{`null`, `0`, `9`, `1.0`, `1e0`, `"1"`, `true`, `-1`} {
			old := `"schemaVersion":1`
			if field == "columnCount" {
				old = `"columnCount":8`
			}
			invalid = append(invalid, strings.Replace(csvValidBody, old, fmt.Sprintf(`"%s":%s`, field, value), 1))
		}
	}
	for _, body := range invalid {
		send(http.MethodPost, path, body, "application/json", headers, 100001)
	}
	send(http.MethodPost, path, csvValidBody+strings.Repeat(" ", 8192-len(csvValidBody)), "application/json; charset=utf-8", headers, 0)
	send(http.MethodPost, path, csvValidBody+strings.Repeat(" ", 8193-len(csvValidBody)), "application/json", headers, 100001)
	send(http.MethodPost, path, `{"config":null,"expectedUpdatedAt":null}`, "application/json", headers, 0)
	require.Nil(t, port.input.Config)
	for _, tc := range []struct {
		err  error
		code int
	}{{user.ErrInvalidInput, 100001}, {user.ErrPermissionDenied, 120001}, {user.ErrPreferencesConflict, 300104}, {errors.New("private SQL secret"), 900000}} {
		port.err = tc.err // Application errors still originate from the already validated storage call.
		if tc.code == 100001 || tc.code == 120001 {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Header.Set("X-MoeURL-Expected-User-ID", csvActorID)
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
			w := httptest.NewRecorder()
			auth.CurrentUserMiddleware(csvIdentity{})(http.HandlerFunc(h.Get)).ServeHTTP(w, r)
			require.Contains(t, w.Body.String(), fmt.Sprintf(`"code":%d`, tc.code))
		} else {
			send(http.MethodGet, path, "", "", headers, tc.code)
		}
	}
	require.NotContains(t, logs.String(), "private SQL secret")
	require.NotContains(t, logs.String(), "schemaVersion")
}

func TestCSVMappingPreferenceDefaultLoggerSafelyHandlesFailure(t *testing.T) {
	port := &csvRequestPort{err: errors.New("private SQL secret")}
	h := user.NewCSVMappingPreferenceHandler(port, nil)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/user/csv-mapping-preference", nil)
	r.Header.Set("X-MoeURL-Expected-User-ID", csvActorID)
	r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
	w := httptest.NewRecorder()
	auth.CurrentUserMiddleware(csvIdentity{})(http.HandlerFunc(h.Get)).ServeHTTP(w, r)
	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.Contains(t, w.Body.String(), `"code":900000`)
	require.NotContains(t, w.Body.String(), "private SQL secret")
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, 1, port.calls)
}

// Recovery carries no stale config or client version, and retains the normal identity and envelope checks.
func TestCSVMappingPreferenceRecoveryStrictHTTP(t *testing.T) {
	const path = "/api/v1/user/csv-mapping-preference/recover"
	for _, tc := range []struct {
		name, body, media, suffix string
		headers                   []string
		serviceError              error
		code, calls               int
	}{
		{name: "valid", body: "{}", media: "application/json", headers: []string{csvActorID}, calls: 1},
		{name: "limit", body: "{}" + strings.Repeat(" ", 8190), media: "application/json; charset=utf-8", headers: []string{csvActorID}, calls: 1},
		{name: "too_large", body: "{}" + strings.Repeat(" ", 8191), media: "application/json", headers: []string{csvActorID}, code: 100001},
		{name: "missing_owner", body: "{}", media: "application/json", code: 120001},
		{name: "wrong_owner", body: "{}", media: "application/json", headers: []string{"other"}, code: 120001},
		{name: "duplicate_owner", body: "{}", media: "application/json", headers: []string{csvActorID, csvActorID}, code: 120001},
		{name: "media", body: "{}", media: "text/plain", headers: []string{csvActorID}, code: 100001},
		{name: "query", body: "{}", media: "application/json", suffix: "?userId=other", headers: []string{csvActorID}, code: 100001},
		{name: "empty_query", body: "{}", media: "application/json", suffix: "?", headers: []string{csvActorID}, code: 100001},
		{name: "service_denied", body: "{}", media: "application/json", headers: []string{csvActorID}, serviceError: user.ErrPermissionDenied, code: 120001, calls: 1},
		{name: "service_failure", body: "{}", media: "application/json", headers: []string{csvActorID}, serviceError: errors.New("private recovery failure"), code: 900000, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := &csvRequestPort{err: tc.serviceError}
			var logs bytes.Buffer
			h := user.NewCSVMappingPreferenceHandler(port, slog.New(slog.NewJSONHandler(&logs, nil)))
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path+tc.suffix, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.media)
			for _, v := range tc.headers {
				r.Header.Add("X-MoeURL-Expected-User-ID", v)
			}
			r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
			w := httptest.NewRecorder()
			auth.CurrentUserMiddleware(csvIdentity{})(http.HandlerFunc(h.Recover)).ServeHTTP(w, r)
			status := 200
			if tc.code == 900000 {
				status = 500
			}
			require.Equal(t, status, w.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			var reply struct{ Code int }
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &reply))
			require.Equal(t, tc.code, reply.Code, w.Body.String())
			require.Equal(t, tc.calls, port.calls)
			require.NotContains(t, w.Body.String(), "private recovery failure")
			require.NotContains(t, logs.String(), "private recovery failure")
		})
	}
	for _, body := range []string{"", "null", "[]", "true", "{", "{}{}", "{}garbage", `{"config":null}`, `{"expectedUpdatedAt":null}`, `{"x":1,"x":2}`} {
		port := &csvRequestPort{}
		h := user.NewCSVMappingPreferenceHandler(port, nil)
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-MoeURL-Expected-User-ID", csvActorID)
		r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "session"})
		w := httptest.NewRecorder()
		auth.CurrentUserMiddleware(csvIdentity{})(http.HandlerFunc(h.Recover)).ServeHTTP(w, r)
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), `"code":100001`)
		require.Zero(t, port.calls)
	}
}
