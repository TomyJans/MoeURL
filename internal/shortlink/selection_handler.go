package shortlink

import (
	"errors"
	"log/slog"
	"mime"
	"net/http"
)

type SelectionHandler struct {
	service SelectionPort
	logger  *slog.Logger
}

func NewSelectionHandler(service SelectionPort, logger *slog.Logger) *SelectionHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &SelectionHandler{service: service, logger: logger}
}

func (h *SelectionHandler) Own(w http.ResponseWriter, r *http.Request)   { h.serve(w, r, false) }
func (h *SelectionHandler) Admin(w http.ResponseWriter, r *http.Request) { h.serve(w, r, true) }

func (h *SelectionHandler) serve(w http.ResponseWriter, r *http.Request, admin bool) {
	w.Header().Set("Cache-Control", "no-store")
	actor, err := noteActor(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" || r.URL.ForceQuery {
		h.fail(w, r, ErrInvalidInput)
		return
	}
	input, err := decodeSelection(r.Body)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var result SelectionResult
	if admin {
		result, err = h.service.SelectAdmin(r.Context(), actor, input)
	} else {
		result, err = h.service.SelectOwn(r.Context(), actor, input)
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	ok(w, result)
}

func (h *SelectionHandler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrSelectionLimit) {
		businessError(w, 200123, "Short link selection limit exceeded")
		return
	}
	if !errors.Is(err, ErrInvalidInput) && !errors.Is(err, ErrInvalidStatus) && !errors.Is(err, ErrPermissionDenied) {
		err = errors.New("short_link_selection_failed")
	}
	writeBusinessOrSystemError(w, r, h.logger, err)
}
