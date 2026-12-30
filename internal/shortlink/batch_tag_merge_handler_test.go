package shortlink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/stretchr/testify/require"
)

const mergeJSON = `{"items":[{"id":"10000000-0000-4000-8000-000000000001","expectedUpdatedAt":"2026-12-30T03:00:00.123456789Z"}],"fromTags":["old","legacy"],"toTag":"new"}`

// TestBatchTagMergeStrictJSON preserves raw array bytes until every tag's Unicode is validated.
func TestBatchTagMergeStrictJSON(t *testing.T) {
	for _, raw := range []string{
		``, `[]`, `null`, `{`, `{"items":`, `{"items":[]`, `{"items":[],`, `{"items":[]}`, `{"items":[],"fromTags":[]}`,
		strings.Replace(mergeJSON, `"fromTags"`, `"FromTags"`, 1),
		strings.Replace(mergeJSON, `"toTag":"new"`, `"unknown":"new"`, 1),
		strings.Replace(mergeJSON, `"toTag":"new"`, `"toTag":"new","toTag":"other"`, 1),
		strings.Replace(mergeJSON, `"old","legacy"`, `"old","old"`, 1),
		strings.Replace(mergeJSON, `"old","legacy"`, `"old"," old "`, 1),
		strings.Replace(mergeJSON, `"old","legacy"`, `"old"`, 1),
		strings.Replace(mergeJSON, `["old","legacy"]`, `null`, 1),
		strings.Replace(mergeJSON, `["old","legacy"]`, `"old"`, 1),
		strings.Replace(mergeJSON, `"old","legacy"`, `null,"legacy"`, 1),
		strings.Replace(mergeJSON, `"old","legacy"`, `1,"legacy"`, 1),
		strings.Replace(mergeJSON, `"old"`, `"\ud800"`, 1),
		strings.Replace(mergeJSON, `"legacy"`, `"\udfff"`, 1),
		strings.Replace(mergeJSON, `"new"`, `"\ud800"`, 1),
		strings.Replace(mergeJSON, `"old"`, `"\told"`, 1),
		strings.Replace(mergeJSON, `"new"`, `"new\n"`, 1),
		strings.Replace(mergeJSON, `"old"`, `"`+string([]byte{0xff})+`"`, 1),
		strings.Replace(mergeJSON, `"new"`, `null`, 1),
		strings.Replace(mergeJSON, `"new"`, `7`, 1),
		strings.Replace(mergeJSON, `"expectedUpdatedAt":`, `"id":"10000000-0000-4000-8000-000000000001","expectedUpdatedAt":`, 1),
		strings.Replace(mergeJSON, `"expectedUpdatedAt"`, `"ExpectedUpdatedAt"`, 1),
		strings.Replace(mergeJSON, `"expectedUpdatedAt":"2026-12-30T03:00:00.123456789Z"`, `"expectedUpdatedAt":null`, 1),
		mergeJSON + ` {}`, mergeJSON + `x`, strings.Repeat(" ", 65537) + mergeJSON,
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := decodeBatchTagMerge(strings.NewReader(raw))
			require.ErrorIs(t, err, ErrInvalidInput)
		})
	}
	_, err := decodeBatchTagMerge(batchNoteBrokenReader{})
	require.ErrorIs(t, err, ErrInvalidInput)
	for _, raw := range []string{mergeJSON, strings.Repeat(" ", 65536-len(mergeJSON)) + mergeJSON, strings.Replace(mergeJSON, `"old"`, `" old "`, 1), strings.Replace(mergeJSON, `"new"`, `"old"`, 1), strings.Replace(mergeJSON, `"legacy"`, `"\ud83d\ude00"`, 1)} {
		input, err := decodeBatchTagMerge(strings.NewReader(raw))
		require.NoError(t, err)
		require.Equal(t, "old", input.FromTags[0])
		require.Len(t, input.FromTags, 2)
		require.Len(t, input.Items, 1)
	}
}

type tagMergeFailurePort struct{ err error }

func (p tagMergeFailurePort) MergeOwnTags(_ context.Context, _ auth.CurrentUser, input BatchTagMergeInput) (BatchTagsResult, error) {
	if len(input.Items) != 1 || len(input.FromTags) != 2 || input.FromTags[0] != "old" || input.FromTags[1] != "legacy" || input.ToTag != "new" {
		return BatchTagsResult{}, errors.New("unexpected request")
	}
	return BatchTagsResult{ChangedCount: 1}, p.err
}
func (p tagMergeFailurePort) MergeAdminTags(ctx context.Context, actor auth.CurrentUser, input BatchTagMergeInput) (BatchTagsResult, error) {
	_, err := p.MergeOwnTags(ctx, actor, input)
	return BatchTagsResult{UnchangedCount: 1}, err
}

// TestBatchTagMergeHTTPBoundary checks independent dispatch, no-store, framing, actor pinning and safe error output.
func TestBatchTagMergeHTTPBoundary(t *testing.T) {
	for _, tc := range []struct {
		err          error
		status, code int
	}{{nil, 200, 0}, {ErrInvalidInput, 200, 100001}, {ErrPermissionDenied, 200, 120001}, {ErrShortLinkMissing, 200, 200104}, {ErrTransferConflict, 200, 200116}, {errors.New("private-merge-tag SQL values"), 500, 900000}} {
		var logs bytes.Buffer
		h := NewBatchTagMergeHandler(tagMergeFailurePort{tc.err}, slog.New(slog.NewTextHandler(&logs, nil)))
		for i, run := range []http.HandlerFunc{h.MergeOwn, h.MergeAdmin} {
			r := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(mergeJSON))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			run(w, r)
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			var result struct {
				Code int             `json:"code"`
				Data BatchTagsResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
			require.Equal(t, tc.code, result.Code)
			if tc.err == nil {
				if i == 0 {
					require.Equal(t, 1, result.Data.ChangedCount)
				} else {
					require.Equal(t, 1, result.Data.UnchangedCount)
				}
			}
			require.NotContains(t, logs.String(), "private-merge-tag")
			require.NotContains(t, logs.String(), "SQL values")
			require.NotContains(t, w.Body.String(), "private-merge-tag")
		}
	}
	h := NewBatchTagMergeHandler(tagMergeFailurePort{}, nil)
	for _, tc := range []struct {
		url, media, body string
		identity         bool
		code             int
	}{
		{"/?x=1", "application/json", mergeJSON, false, 100001}, {"/?", "application/json", mergeJSON, false, 100001}, {"/", "text/plain", mergeJSON, false, 100001}, {"/", "application/json; broken", mergeJSON, false, 100001}, {"/", "", mergeJSON, false, 100001}, {"/", "application/json", "{}", false, 100001}, {"/", "application/json", mergeJSON, true, 120001},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", tc.url, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.media)
		if tc.identity {
			r.Header.Set("X-MoeURL-Expected-User-ID", "invalid")
		}
		w := httptest.NewRecorder()
		h.MergeOwn(w, r)
		require.Equal(t, 200, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var envelope struct {
			Code int `json:"code"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
		require.Equal(t, tc.code, envelope.Code)
	}
}
