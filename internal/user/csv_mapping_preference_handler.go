package user

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/middleware"
	"io"
	"log/slog"
	"mime"
	"net/http"
)

type CSVMappingPreferencePort interface {
	Get(context.Context, auth.CurrentUser) (CSVMappingPreferenceResult, error)
	Update(context.Context, auth.CurrentUser, UpdateCSVMappingPreferenceInput) (CSVMappingPreferenceResult, error)
	Recover(context.Context, auth.CurrentUser) (CSVMappingPreferenceResult, error)
}
type CSVMappingPreferenceHandler struct {
	service CSVMappingPreferencePort
	logger  *slog.Logger
}

func NewCSVMappingPreferenceHandler(service CSVMappingPreferencePort, logger *slog.Logger) *CSVMappingPreferenceHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &CSVMappingPreferenceHandler{service, logger}
}

// Get reads an explicit current-account snapshot and never accepts a caller-selected owner.
func (h *CSVMappingPreferenceHandler) Get(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		businessError(w, 100001, "Invalid request")
		return
	}
	if !csvMappingOwnerMatches(r) {
		businessError(w, 120001, "Permission denied")
		return
	}
	result, err := h.service.Get(r.Context(), auth.UserFromContext(r.Context()))
	h.respond(w, r, result, err)
}

// Update bounds and decodes only the complete fixed position metadata document.
func (h *CSVMappingPreferenceHandler) Update(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		businessError(w, 100001, "Invalid request")
		return
	}
	input, err := decodeCSVMappingPreferenceInput(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil {
		businessError(w, 100001, "Invalid request")
		return
	}
	if !csvMappingOwnerMatches(r) {
		businessError(w, 120001, "Permission denied")
		return
	}
	result, err := h.service.Update(r.Context(), auth.UserFromContext(r.Context()), input)
	h.respond(w, r, result, err)
}

func csvMappingOwnerMatches(r *http.Request) bool {
	values := r.Header.Values("X-MoeURL-Expected-User-ID")
	actor := auth.UserFromContext(r.Context())
	return actor.ID != "" && len(values) == 1 && values[0] == actor.ID
}

// Recover accepts no client snapshot and returns only a committed current-account version fence.
func (h *CSVMappingPreferenceHandler) Recover(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		businessError(w, 100001, "Invalid request")
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	if err = decodeCSVMappingObject(decoder, map[string]func() error{}); err != nil {
		businessError(w, 100001, "Invalid request")
		return
	}
	if err = decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		businessError(w, 100001, "Invalid request")
		return
	}
	if !csvMappingOwnerMatches(r) {
		businessError(w, 120001, "Permission denied")
		return
	}
	result, err := h.service.Recover(r.Context(), auth.UserFromContext(r.Context()))
	h.respond(w, r, result, err)
}

// decodeCSVMappingObject checks every nesting level so duplicate and escaped-alias keys cannot disappear.
func decodeCSVMappingObject(decoder *json.Decoder, fields map[string]func() error) error {
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return ErrInvalidInput
	}
	seen := make(map[string]bool, len(fields))
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return ErrInvalidInput
		}
		key, valid := token.(string)
		decode, known := fields[key]
		if !valid || !known || seen[key] {
			return ErrInvalidInput
		}
		seen[key] = true
		if err = decode(); err != nil {
			return ErrInvalidInput
		}
	}
	token, err = decoder.Token()
	if err != nil || token != json.Delim('}') || len(seen) != len(fields) {
		return ErrInvalidInput
	}
	return nil
}

func decodeCSVMappingPreferenceInput(body io.Reader) (UpdateCSVMappingPreferenceInput, error) {
	var input UpdateCSVMappingPreferenceInput
	decoder := json.NewDecoder(body)
	err := decodeCSVMappingObject(decoder, map[string]func() error{
		"config": func() error {
			var raw json.RawMessage
			if err := decoder.Decode(&raw); err != nil {
				return err
			}
			if string(raw) == "null" {
				return nil
			}
			var config CSVMappingConfig
			var version, count *int16
			var target *int16
			nested := json.NewDecoder(bytes.NewReader(raw))
			err := decodeCSVMappingObject(nested, map[string]func() error{
				"schemaVersion": func() error { return nested.Decode(&version) },
				"columnCount":   func() error { return nested.Decode(&count) },
				"columns": func() error {
					return decodeCSVMappingObject(nested, map[string]func() error{
						"target":                   func() error { return nested.Decode(&target) },
						"title":                    func() error { return nested.Decode(&config.Columns.Title) },
						"tags":                     func() error { return nested.Decode(&config.Columns.Tags) },
						"customSlug":               func() error { return nested.Decode(&config.Columns.CustomSlug) },
						"redirectMode":             func() error { return nested.Decode(&config.Columns.RedirectMode) },
						"expiresAt":                func() error { return nested.Decode(&config.Columns.ExpiresAt) },
						"maxVisits":                func() error { return nested.Decode(&config.Columns.MaxVisits) },
						"intermediateDelaySeconds": func() error { return nested.Decode(&config.Columns.IntermediateDelaySeconds) },
					})
				},
			})
			if err != nil || version == nil || count == nil || target == nil {
				return ErrInvalidInput
			}
			config.SchemaVersion = *version
			config.ColumnCount = *count
			config.Columns.Target = *target
			if err = validateCSVMappingConfig(&config); err != nil {
				return err
			}
			input.Config = &config
			return nil
		},
		"expectedUpdatedAt": func() error { return decoder.Decode(&input.ExpectedUpdatedAt) },
	})
	if err != nil {
		return input, ErrInvalidInput
	}
	if err = decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return input, ErrInvalidInput
	}
	return input, nil
}

func (h *CSVMappingPreferenceHandler) respond(w http.ResponseWriter, r *http.Request, result CSVMappingPreferenceResult, err error) {
	switch {
	case err == nil:
		ok(w, result)
	case errors.Is(err, ErrInvalidInput):
		businessError(w, 100001, "Invalid request")
	case errors.Is(err, ErrPermissionDenied):
		businessError(w, 120001, "Permission denied")
	case errors.Is(err, ErrPreferencesConflict):
		businessError(w, CodePreferencesConflict, "Preferences changed")
	default:
		h.logger.ErrorContext(r.Context(), "csv_mapping_preference_failed", "request_id", middleware.RequestIDFromContext(r.Context()), "error_type", fmt.Sprintf("%T", err))
		writeJSON(w, http.StatusInternalServerError, response{Code: 900000, Message: "Internal server error", Data: nil, Meta: map[string]any{}})
	}
}
