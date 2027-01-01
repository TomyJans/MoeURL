package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSameOriginProtectsCredentialedMutation(t *testing.T) {
	handler := SameOrigin("https://links.example.test")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, tc := range []struct {
		name, origin, fetch string
		want                int
	}{
		{"same origin", "https://links.example.test", "same-origin", 204},
		{"cross origin", "https://evil.example.test", "same-site", 200},
		{"cross site metadata", "", "cross-site", 200},
		{"bad origin", "null", "", 200},
		{"same origin without metadata", "https://links.example.test", "", 204},
		{"missing origin metadata", "", "same-origin", 200},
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
	handler := SameOrigin("https://links.example.test")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, origin := range []string{"http://links.example.test", "https://links.example.test:444", "https://user@links.example.test", "https://links.example.test/path", "https://links.example.test:", "https://links.example.test:0443", "https://[fe80::1%25eth0]", "https://[::1", "https://bad host", "https://links.example.test:abc", "https://links.example.test:0", "https://links.example.test:65536"} {
		r := httptest.NewRequest(http.MethodPost, "https://links.example.test/api", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code, origin)
		require.Contains(t, w.Body.String(), `"code":100001`)
	}
	require.True(t, originMatchesCanonical("https://links.example.test:9", "https://links.example.test:9"))
	require.True(t, originMatchesCanonical("https://links.example.test:999", "https://links.example.test:999"))
}

func TestSameOriginNormalizesOnlyDefaultPortsAndRejectsMissingOrDuplicateOrigin(t *testing.T) {
	handler := SameOrigin("https://links.example.test")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, values := range [][]string{nil, {"https://links.example.test", "https://links.example.test"}} {
		r := httptest.NewRequest(http.MethodPost, "https://links.example.test/api", nil)
		for _, value := range values {
			r.Header.Add("Origin", value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, "http://internal-proxy:8080/api", nil)
	r.Header.Set("Origin", "https://links.example.test:443")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	require.Equal(t, 204, w.Code)
	for _, origin := range []string{"https://links.example.test:444", "https://links.example.test/path", "https://user@links.example.test", "https://links.example.test?x=1", "https://links.example.test#x", "null"} {
		r := httptest.NewRequest(http.MethodPost, "https://links.example.test/api", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		require.Equal(t, 200, w.Code, origin)
	}
}
