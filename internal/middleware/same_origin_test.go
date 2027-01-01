package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSameOriginProtectsCredentialedMutation(t *testing.T) {
	handler := SameOrigin(true)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, tc := range []struct {
		name, origin, fetch string
		want                int
	}{
		{"same origin", "https://links.example.test", "same-origin", 204},
		{"cross origin", "https://evil.example.test", "same-site", 200},
		{"cross site metadata", "", "cross-site", 200},
		{"bad origin", "null", "", 200},
		{"same origin metadata without Origin", "", "same-origin", 204},
		{"missing origin metadata", "", "", 200},
		{"same site metadata", "https://links.example.test", "same-site", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "https://links.example.test/api", nil)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.fetch != "" {
				r.Header.Set("Sec-Fetch-Site", tc.fetch)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			require.Equal(t, tc.want, w.Code)
			if tc.want == 200 {
				require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
				require.Contains(t, w.Body.String(), `"code":100001`)
			}
		})
	}
}

func TestSameOriginRequiresExpectedSchemeAndHost(t *testing.T) {
	handler := SameOrigin(true)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, origin := range []string{"http://links.example.test", "https://links.example.test:444", "https://user@links.example.test", "https://links.example.test/path"} {
		r := httptest.NewRequest(http.MethodPost, "https://links.example.test/api", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code, origin)
		require.Contains(t, w.Body.String(), `"code":100001`)
	}
}
