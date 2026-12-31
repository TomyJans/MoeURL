package oidc

import (
	"bytes"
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
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// IdentityLinkHandler exposes the private directory and an independent browser callback.
type IdentityLinkHandler struct {
	service   IdentityLinkPort
	transport *Handler
}

// NewIdentityLinkHandler creates a handler that never changes the login cookie.
func NewIdentityLinkHandler(service IdentityLinkPort, secureCookies bool, logger *slog.Logger) *IdentityLinkHandler {
	return &IdentityLinkHandler{service, NewHandler(nil, nil, secureCookies, logger)}
}

// List requires an explicit canonical expected owner and a live raw session cookie.
func (h *IdentityLinkHandler) List(w http.ResponseWriter, r *http.Request) {
	h.transport.noStore(w)
	expected, session, err := identityLinkRequest(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		h.writeError(w, r, ErrInvalidInput)
		return
	}
	result, err := h.service.List(r.Context(), session, expected)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.transport.writeJSON(w, 200, handlerResponse{Code: 0, Message: "OK", Data: result, Meta: map[string]any{}})
}

// Start accepts one strict password object and projects only public navigation metadata.
func (h *IdentityLinkHandler) Start(w http.ResponseWriter, r *http.Request) {
	h.transport.noStore(w)
	expected, session, err := identityLinkRequest(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	password, err := decodeIdentityLinkStart(w, r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	result, err := h.service.Start(r.Context(), session, expected, chi.URLParam(r, "providerKey"), password)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: result.BindingCookieName, Value: result.BrowserBinding, Path: identityLinkCallbackPath(chi.URLParam(r, "providerKey")), Expires: result.ExpiresAt, HttpOnly: true, Secure: h.transport.secureCookies, SameSite: http.SameSiteLaxMode})
	// The internal result has no JSON fields. Never pass it to the response encoder.
	public := struct {
		AuthorizationURL string    `json:"authorizationUrl"`
		ExpiresAt        time.Time `json:"expiresAt"`
	}{result.AuthorizationURL, result.ExpiresAt}
	h.transport.writeJSON(w, 200, handlerResponse{Code: 0, Message: "OK", Data: public, Meta: map[string]any{}})
}

// Callback accepts top-level IdP navigation and clears only its state-derived correlation cookie.
func (h *IdentityLinkHandler) Callback(w http.ResponseWriter, r *http.Request) {
	h.transport.noStore(w)
	state := r.URL.Query().Get("state")
	name := identityLinkCookieName(state)
	key := chi.URLParam(r, "providerKey")
	browser, session := "", ""
	if cookie, err := r.Cookie(name); err == nil {
		browser = cookie.Value
	}
	if cookie, err := r.Cookie(auth.SessionCookieName); err == nil {
		session = cookie.Value
	}
	http.SetCookie(w, &http.Cookie{Name: name, Path: identityLinkCallbackPath(key), Expires: time.Unix(1, 0), MaxAge: -1, HttpOnly: true, Secure: h.transport.secureCookies, SameSite: http.SameSiteLaxMode})
	err := h.service.Callback(r.Context(), session, key, r.URL.Query().Get("code"), state, browser)
	result := "linked"
	switch {
	case err == nil:
	case errors.Is(err, ErrIdentityLinkConflict):
		result = "conflict"
	case errors.Is(err, ErrIdentityNotAllowed), errors.Is(err, auth.ErrPasswordUnavailable):
		result = "not_allowed"
	case errors.Is(err, auth.ErrInvalidSession):
		result = "session_expired"
	case errors.Is(err, ErrOIDCReauthenticationRequired):
		result = "reauthentication_required"
	case errors.Is(err, ErrLoginFailed), errors.Is(err, auth.ErrLoginRateLimited), errors.Is(err, ErrProviderNotFound), errors.Is(err, ErrRuntimeUnavailable), errors.Is(err, ErrSecretUnavailable):
		result = "failed"
	default:
		h.transport.logFailure(r, "identity_link_callback", key, err)
		result = "failed"
	}
	http.Redirect(w, r, "/profile?oidcLinkResult="+result, http.StatusSeeOther)
}
func identityLinkRequest(r *http.Request) (string, string, error) {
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
func decodeIdentityLinkStart(w http.ResponseWriter, r *http.Request) (string, error) {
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
	password := ""
	seen := false
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil || token != "currentPassword" || seen {
			return "", ErrInvalidInput
		}
		seen = true
		token, err = decoder.Token()
		if err != nil {
			return "", ErrInvalidInput
		}
		var ok bool
		password, ok = token.(string)
		if !ok {
			return "", ErrInvalidInput
		}
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') || (seen && password == "") || len(password) > 4096 {
		return "", ErrInvalidInput
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return "", ErrInvalidInput
	}
	return password, nil
}
func (h *IdentityLinkHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := 200, CodeInvalidRequest, "Invalid request"
	switch {
	case errors.Is(err, ErrInvalidInput), errors.Is(err, auth.ErrInvalidPasswordInput):
	case errors.Is(err, ErrPermissionDenied):
		code, message = CodePermissionDenied, "Permission denied"
	case errors.Is(err, auth.ErrInvalidSession):
		status, code, message = 401, auth.CodeInvalidCredentials, "Invalid session"
	case errors.Is(err, auth.ErrInvalidCredentials):
		code, message = auth.CodeInvalidCredentials, "Invalid current password"
	case errors.Is(err, auth.ErrLoginRateLimited):
		code, message = auth.CodeLoginRateLimited, "Temporarily unavailable"
	case errors.Is(err, auth.ErrPasswordUnavailable):
		code, message = 110105, "Local password unavailable"
	case errors.Is(err, ErrOIDCReauthenticationRequired):
		code, message = 340108, "Recent OIDC authentication required"
	case errors.Is(err, ErrProviderNotFound):
		code, message = CodeProviderNotFound, "Provider unavailable"
	case errors.Is(err, ErrRuntimeUnavailable), errors.Is(err, ErrSecretUnavailable):
		code, message = CodeRuntimeUnavailable, "OIDC unavailable"
	case errors.Is(err, ErrIdentityLinkConflict):
		code, message = 340106, "Identity binding conflict"
	case errors.Is(err, ErrIdentityNotAllowed):
		code, message = 340107, "Identity not allowed"
	default:
		status, code, message = 500, CodeInternalServerError, "Internal server error"
		h.transport.logger.ErrorContext(r.Context(), "oidc_identity_link_failed", "request_id", middleware.RequestIDFromContext(r.Context()), "category", "infrastructure")
	}
	h.transport.writeJSON(w, status, handlerResponse{Code: code, Message: message, Data: nil, Meta: map[string]any{}})
}
