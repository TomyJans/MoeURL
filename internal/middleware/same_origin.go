package middleware

import (
	"net/http"
	"net/url"
	"strings"
)

// SameOrigin rejects cookie-authenticated writes carrying cross-origin or cross-site metadata.
// Requests without browser origin metadata remain available to non-browser JSON clients.
func SameOrigin(secureCookies bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			reject := func() {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"code":100001,"message":"Invalid request","data":null,"meta":{}}` + "\n"))
			}
			site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
			if site != "" && site != "same-origin" {
				reject()
				return
			}
			originValues := r.Header.Values("Origin")
			if len(originValues) > 1 {
				reject()
				return
			}
			if len(originValues) == 0 && site != "same-origin" {
				reject()
				return
			}
			if len(originValues) == 1 {
				origin, err := url.Parse(originValues[0])
				expectedScheme := "http"
				if secureCookies {
					expectedScheme = "https"
				}
				if err != nil || origin.User != nil || origin.Host == "" || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" || !strings.EqualFold(origin.Scheme, expectedScheme) || !strings.EqualFold(origin.Host, r.Host) {
					reject()
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
