package shortlink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"unicode/utf8"

	"github.com/TomyJan/MoeURL/internal/auth"
)

// BatchTagMergePort exposes independent own and administrative bounded merge operations.
type BatchTagMergePort interface {
	MergeOwnTags(context.Context, auth.CurrentUser, BatchTagMergeInput) (BatchTagsResult, error)
	MergeAdminTags(context.Context, auth.CurrentUser, BatchTagMergeInput) (BatchTagsResult, error)
}

// BatchTagMergeHandler strictly decodes merge requests without logging tag text.
type BatchTagMergeHandler struct {
	service BatchTagMergePort
	logger  *slog.Logger
}

// NewBatchTagMergeHandler binds bounded merge operations with a safe default logger.
func NewBatchTagMergeHandler(service BatchTagMergePort, logger *slog.Logger) *BatchTagMergeHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &BatchTagMergeHandler{service, logger}
}

// MergeOwn handles a fixed selection with current ownership authorization.
func (h *BatchTagMergeHandler) MergeOwn(w http.ResponseWriter, r *http.Request) {
	h.handle(w, r, false)
}

// MergeAdmin handles a fixed selection with current administrative authorization.
func (h *BatchTagMergeHandler) MergeAdmin(w http.ResponseWriter, r *http.Request) {
	h.handle(w, r, true)
}

func (h *BatchTagMergeHandler) handle(w http.ResponseWriter, r *http.Request, admin bool) {
	w.Header().Set("Cache-Control", "no-store")
	actor, err := noteActor(r)
	var result BatchTagsResult
	if err == nil {
		media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaErr != nil || media != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			err = ErrInvalidInput
		} else {
			var input BatchTagMergeInput
			input, err = decodeBatchTagMerge(r.Body)
			if err == nil {
				if admin {
					result, err = h.service.MergeAdminTags(r.Context(), actor, input)
				} else {
					result, err = h.service.MergeOwnTags(r.Context(), actor, input)
				}
			}
		}
	}
	writeTransferResult(w, r, result, err, h.logger, "short_link_batch_tag_merge_failed")
}

// decodeBatchTagMerge retains each raw array string until Unicode and exact-field checks are complete.
func decodeBatchTagMerge(body io.Reader) (BatchTagMergeInput, error) {
	var input BatchTagMergeInput
	raw, err := io.ReadAll(io.LimitReader(body, 65537))
	if err != nil || len(raw) > 65536 || !utf8.Valid(raw) {
		return input, ErrInvalidInput
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return input, ErrInvalidInput
	}
	fields := make(map[string]json.RawMessage, 3)
	for d.More() {
		token, err = d.Token()
		if err != nil {
			return input, ErrInvalidInput
		}
		key, ok := token.(string)
		if !ok || (key != "items" && key != "fromTags" && key != "toTag") {
			return input, ErrInvalidInput
		}
		if _, exists := fields[key]; exists {
			return input, ErrInvalidInput
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return input, ErrInvalidInput
		}
		fields[key] = value
	}
	if _, err = d.Token(); err != nil || len(fields) != 3 || !errors.Is(d.Decode(new(any)), io.EOF) {
		return input, ErrInvalidInput
	}
	if !validNoteJSONString(fields["toTag"]) {
		return input, ErrInvalidInput
	}
	_ = json.Unmarshal(fields["toTag"], &input.ToTag)
	var from []json.RawMessage
	if json.Unmarshal(fields["fromTags"], &from) != nil {
		return input, ErrInvalidInput
	}
	input.FromTags = make([]string, len(from))
	for i, value := range from {
		if !validNoteJSONString(value) {
			return input, ErrInvalidInput
		}
		_ = json.Unmarshal(value, &input.FromTags[i])
	}
	wrapped := append([]byte(`{"items":`), fields["items"]...)
	wrapped = append(wrapped, '}')
	items, err := decodeBatchNoteItems(bytes.NewReader(wrapped), false)
	if err != nil {
		return input, err
	}
	input.Items = make([]BatchTagItem, len(items))
	for i, item := range items {
		input.Items[i] = BatchTagItem{ID: item.ID, ExpectedUpdatedAt: item.ExpectedUpdatedAt}
	}
	_, _, input.FromTags, input.ToTag, err = normalizeBatchTagMerge(input)
	return input, err
}
