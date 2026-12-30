package shortlink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/stretchr/testify/require"
)

type selectionFake struct {
	ownCalls, adminCalls int
	result               SelectionResult
	err                  error
}

func (f *selectionFake) SelectOwn(context.Context, auth.CurrentUser, SelectionInput) (SelectionResult, error) {
	f.ownCalls++
	return f.result, f.err
}
func (f *selectionFake) SelectAdmin(context.Context, auth.CurrentUser, SelectionInput) (SelectionResult, error) {
	f.adminCalls++
	return f.result, f.err
}

func TestSelectionDecoderRequiresExactlyFiveStringFilters(t *testing.T) {
	valid := "{\"status\":\"active\",\"q\":\"x\",\"tag\":\"work\",\"noteStatus\":\"present\",\"noteQuery\":\"needle\"}"
	got, err := decodeSelection(strings.NewReader(valid))
	require.NoError(t, err)
	require.Equal(t, SelectionInput{ListExportInput: ListExportInput{Status: "active", Query: "x", Tag: "work", NoteStatus: "present"}, NoteQuery: "needle"}, got)
	for _, raw := range []string{
		"{}", "{\"status\":\"\",\"q\":\"\",\"tag\":\"\",\"noteStatus\":\"\"}",
		"{\"status\":\"\",\"q\":\"\",\"tag\":\"\",\"noteStatus\":\"\",\"noteQuery\":\"\",\"extra\":\"x\"}",
		"{\"status\":\"\",\"status\":\"\",\"q\":\"\",\"tag\":\"\",\"noteStatus\":\"\",\"noteQuery\":\"\"}",
		"{\"status\":null,\"q\":\"\",\"tag\":\"\",\"noteStatus\":\"\",\"noteQuery\":\"\"}",
		"{\"status\":\"\",\"q\":\"\",\"tag\":\"\",\"noteStatus\":\"\",\"noteQuery\":\"\"} {}",
	} {
		_, err := decodeSelection(strings.NewReader(raw))
		require.ErrorIs(t, err, ErrInvalidInput, raw)
	}
}

func TestSelectionHandlerKeepsNoStoreAndRoutesNarrowDTO(t *testing.T) {
	fake := &selectionFake{result: SelectionResult{Items: []SelectionItem{{ID: "id", URL: "https://s.example/a", Title: "title", Tags: []string{"work"}}}}}
	h := NewSelectionHandler(fake, slog.Default())
	for _, tc := range []struct {
		path  string
		admin bool
	}{{"/own", false}, {"/admin", true}} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, strings.NewReader("{\"status\":\"\",\"q\":\"\",\"tag\":\"\",\"noteStatus\":\"\",\"noteQuery\":\"\"}"))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if tc.admin {
			h.Admin(w, r)
		} else {
			h.Own(w, r)
		}
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), "\"title\":\"title\"")
		require.NotContains(t, w.Body.String(), "\"targetUrl\"")
	}
	require.Equal(t, 1, fake.ownCalls)
	require.Equal(t, 1, fake.adminCalls)
}

func TestSelectionHandlerRejectsFramingAndRedactsFailures(t *testing.T) {
	valid := `{"status":"","q":"","tag":"","noteStatus":"","noteQuery":""}`
	for _, tc := range []struct {
		name, path, body, contentType, expectedActor string
		serviceErr                                   error
		code                                         int
	}{
		{name: "actor", path: "/", body: valid, contentType: "application/json", expectedActor: "invalid", code: 120001},
		{name: "media", path: "/", body: valid, contentType: "text/plain", code: 100001},
		{name: "query", path: "/?q=private", body: valid, contentType: "application/json", code: 100001},
		{name: "force-query", path: "/?", body: valid, contentType: "application/json", code: 100001},
		{name: "body", path: "/", body: `{}`, contentType: "application/json", code: 100001},
		{name: "limit", path: "/", body: valid, contentType: "application/json", serviceErr: ErrSelectionLimit, code: 200123},
		{name: "invalid", path: "/", body: valid, contentType: "application/json", serviceErr: ErrInvalidInput, code: 100001},
		{name: "status", path: "/", body: valid, contentType: "application/json", serviceErr: ErrInvalidStatus, code: 100001},
		{name: "permission", path: "/", body: valid, contentType: "application/json", serviceErr: ErrPermissionDenied, code: 120001},
		{name: "infrastructure", path: "/", body: valid, contentType: "application/json", serviceErr: errors.New("private-marker"), code: 900000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			fake := &selectionFake{err: tc.serviceErr}
			h := NewSelectionHandler(fake, nil)
			h.logger = slog.New(slog.NewTextHandler(&logs, nil))
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.contentType)
			if tc.expectedActor != "" {
				r.Header.Set("X-MoeURL-Expected-User-ID", tc.expectedActor)
			}
			w := httptest.NewRecorder()
			h.Own(w, r)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.NotContains(t, w.Body.String(), "private-marker")
			require.NotContains(t, logs.String(), "private-marker")
			require.Contains(t, w.Body.String(), `"code":`+fmt.Sprint(tc.code))
		})
	}
}
