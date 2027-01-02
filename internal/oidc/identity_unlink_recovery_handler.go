package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/middleware"
	"github.com/google/uuid"
)

type IdentityUnlinkRecoveryPort interface {
	PrepareRecovery(ctx context.Context, cookieSessionID, expectedUserID string) (IdentityUnlinkRecoveryOperation, error)
	ExecuteRecovery(ctx context.Context, cookieSessionID, expectedUserID, operationID string) (bool, error)
}

// IdentityUnlinkRecoveryHandler exposes the owner-scoped prepare and execute barrier.
type IdentityUnlinkRecoveryHandler struct {
	service   IdentityUnlinkRecoveryPort
	transport *Handler
}

// NewIdentityUnlinkRecoveryHandler creates a recovery transport that never changes login cookies.
func NewIdentityUnlinkRecoveryHandler(service IdentityUnlinkRecoveryPort, secureCookies bool, logger *slog.Logger) *IdentityUnlinkRecoveryHandler {
	return &IdentityUnlinkRecoveryHandler{service: service, transport: NewHandler(nil, nil, secureCookies, logger)}
}

// Prepare creates a pending server-side recovery operation for the exact authenticated owner.
func (h *IdentityUnlinkRecoveryHandler) Prepare(w http.ResponseWriter, r *http.Request) {
	h.transport.noStore(w)
	expected, session, err := recoveryRequestOwner(r)
	if err == nil {
		err = validateRecoveryJSON(w, r, false)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	operation, err := h.service.PrepareRecovery(r.Context(), session, expected)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	data := struct {
		OperationID string `json:"operationId"`
		ExpiresAt   string `json:"expiresAt"`
	}{operation.OperationID.String(), operation.ExpiresAt.UTC().Format(time.RFC3339Nano)}
	h.transport.writeJSON(w, http.StatusOK, handlerResponse{Code: 0, Message: "OK", Data: data, Meta: map[string]any{}})
}

// Execute completes or replays only the submitted owner-scoped recovery operation.
func (h *IdentityUnlinkRecoveryHandler) Execute(w http.ResponseWriter, r *http.Request) {
	h.transport.noStore(w)
	expected, session, err := recoveryRequestOwner(r)
	operationID := ""
	if err == nil {
		operationID, err = decodeRecoveryJSON(w, r)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	recovered, err := h.service.ExecuteRecovery(r.Context(), session, expected, operationID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.transport.writeJSON(w, http.StatusOK, handlerResponse{Code: 0, Message: "OK", Data: map[string]bool{"recovered": recovered}, Meta: map[string]any{}})
}

func recoveryRequestOwner(r *http.Request) (string, string, error) {
	values := r.Header.Values("X-MoeURL-Expected-User-ID")
	if len(values) != 1 {
		return "", "", ErrInvalidInput
	}
	id, err := uuid.Parse(values[0])
	if err != nil || id == uuid.Nil || id.String() != values[0] {
		return "", "", ErrInvalidInput
	}
	cookie, err := r.Cookie(auth.SessionCookieName)
	if err != nil || cookie.Value == "" {
		return "", "", auth.ErrInvalidSession
	}
	return values[0], cookie.Value, nil
}

func validateRecoveryJSON(w http.ResponseWriter, r *http.Request, execute bool) error {
	_, err := decodeRecoveryBody(w, r, execute)
	return err
}
func decodeRecoveryJSON(w http.ResponseWriter, r *http.Request) (string, error) {
	return decodeRecoveryBody(w, r, true)
}
func decodeRecoveryBody(w http.ResponseWriter, r *http.Request, execute bool) (string, error) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return "", ErrInvalidInput
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<10))
	if err != nil || !utf8.Valid(body) || !validJSONSurrogatePairs(body) {
		return "", ErrInvalidInput
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return "", ErrInvalidInput
	}
	operationID, seen := "", false
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return "", ErrInvalidInput
		}
		key, ok := token.(string)
		if !ok || !execute || key != "operationId" || seen {
			return "", ErrInvalidInput
		}
		seen = true
		token, err = decoder.Token()
		if err != nil {
			return "", ErrInvalidInput
		}
		operationID, ok = token.(string)
		if !ok {
			return "", ErrInvalidInput
		}
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') || (execute && !seen) {
		return "", ErrInvalidInput
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return "", ErrInvalidInput
	}
	if execute {
		id, err := uuid.Parse(operationID)
		if err != nil || id == uuid.Nil || id.String() != operationID || id.Version() != 4 {
			return "", ErrInvalidInput
		}
	}
	return operationID, nil
}

func (h *IdentityUnlinkRecoveryHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := http.StatusOK, CodeInvalidRequest, "Invalid request"
	switch {
	case errors.Is(err, ErrInvalidInput):
	case errors.Is(err, auth.ErrInvalidSession):
		status, code, message = http.StatusUnauthorized, auth.CodeInvalidCredentials, "Invalid session"
	case errors.Is(err, ErrPermissionDenied):
		code, message = CodePermissionDenied, "Permission denied"
	case errors.Is(err, auth.ErrLoginRateLimited):
		code, message = auth.CodeLoginRateLimited, "Temporarily unavailable"
	case errors.Is(err, ErrProviderConflict):
		code, message = 340106, "Recovery operation unavailable"
	default:
		status, code, message = http.StatusInternalServerError, CodeInternalServerError, "Internal server error"
		h.transport.logger.ErrorContext(r.Context(), "oidc_unlink_recovery_failed", "request_id", middleware.RequestIDFromContext(r.Context()), "category", "infrastructure")
	}
	h.transport.writeJSON(w, status, handlerResponse{Code: code, Message: message, Data: nil, Meta: map[string]any{}})
}
