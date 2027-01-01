package oidc

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/middleware"
	"github.com/go-chi/chi/v5"
)

// IdentityUnlinkHandler handles owner-scoped unlink requests without changing cookies.
type IdentityUnlinkHandler struct {
	service   IdentityUnlinkPort
	transport *Handler
}

// NewIdentityUnlinkHandler creates the transport without registering an endpoint.
func NewIdentityUnlinkHandler(service IdentityUnlinkPort, logger *slog.Logger) *IdentityUnlinkHandler {
	return &IdentityUnlinkHandler{service: service, transport: NewHandler(nil, nil, false, logger)}
}

// Unlink processes a single explicit owner-scoped request.
func (h *IdentityUnlinkHandler) Unlink(w http.ResponseWriter, r *http.Request) {
	h.transport.noStore(w)
	expected, session, err := identityLinkRequest(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	password, err := decodeIdentityLinkStart(w, r)
	if err != nil || password == "" {
		h.writeError(w, r, ErrInvalidInput)
		return
	}
	if err := h.service.Unlink(r.Context(), session, expected, chi.URLParam(r, "providerKey"), password); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.transport.writeJSON(w, http.StatusOK, handlerResponse{Code: 0, Message: "OK", Data: map[string]bool{"unlinked": true}, Meta: map[string]any{}})
}

// writeError deliberately leaves login cookies unchanged on every outcome.
func (h *IdentityUnlinkHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := http.StatusOK, CodeInvalidRequest, "Invalid request"
	switch {
	case errors.Is(err, ErrInvalidInput), errors.Is(err, auth.ErrInvalidPasswordInput):
	case errors.Is(err, auth.ErrInvalidCredentials):
		code, message = auth.CodeInvalidCredentials, "Invalid current password"
	case errors.Is(err, auth.ErrLoginRateLimited):
		code, message = auth.CodeLoginRateLimited, "Temporarily unavailable"
	case errors.Is(err, auth.ErrLoginMethodUnavailable):
		code, message = auth.CodeLoginMethodUnavailable, "Local login unavailable"
	case errors.Is(err, auth.ErrPasswordUnavailable):
		code, message = 110105, "Local password unavailable"
	case errors.Is(err, ErrPermissionDenied):
		code, message = CodePermissionDenied, "Permission denied"
	case errors.Is(err, ErrProviderNotFound):
		code, message = CodeProviderNotFound, "Provider unavailable"
	case errors.Is(err, ErrIdentityLinkConflict):
		code, message = 340106, "Identity binding conflict"
	case errors.Is(err, auth.ErrInvalidSession):
		status, code, message = http.StatusUnauthorized, auth.CodeInvalidCredentials, "Invalid session"
	default:
		status, code, message = http.StatusInternalServerError, CodeInternalServerError, "Internal server error"
		h.transport.logger.ErrorContext(r.Context(), "oidc_identity_unlink_failed", "request_id", middleware.RequestIDFromContext(r.Context()), "category", "infrastructure")
	}
	h.transport.writeJSON(w, status, handlerResponse{Code: code, Message: message, Data: nil, Meta: map[string]any{}})
}
