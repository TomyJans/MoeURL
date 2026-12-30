package http_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apphttp "github.com/TomyJan/MoeURL/internal/http"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/shortlink"
	"github.com/stretchr/testify/require"
)

func TestShortLinkSelectionRoutesRejectGuest(t *testing.T) {
	router := apphttp.NewRouter(apphttp.Dependencies{ShortLinkSelection: shortlink.NewService(nil, permission.NewService())})
	for _, path := range []string{"/api/v1/short-link/selection", "/api/v1/admin/short-link/selection"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(`{"status":"","q":"","tag":"","noteStatus":"","noteQuery":""}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"code":120001`)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
}
