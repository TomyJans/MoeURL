package middleware

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// SameOrigin rejects cookie-authenticated writes unless their Origin matches the configured public origin.
func SameOrigin(canonicalOrigin string) func(http.Handler) http.Handler {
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
			if len(originValues) != 1 {
				reject()
				return
			}
			if !originMatchesCanonical(originValues[0], canonicalOrigin) {
				reject()
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func originMatchesCanonical(rawOrigin, canonicalOrigin string) bool {
	origin, err := parseOrigin(rawOrigin)
	if err != nil {
		return false
	}
	canonical, err := parseOrigin(canonicalOrigin)
	if err != nil {
		return false
	}
	return origin.scheme == canonical.scheme && origin.host == canonical.host && origin.port == canonical.port
}

type normalizedOrigin struct{ scheme, host, port string }

func parseOrigin(raw string) (normalizedOrigin, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Host == "" || parsed.Path != "" || parsed.RawPath != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" || parsed.Opaque != "" {
		return normalizedOrigin{}, errors.New("invalid origin")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return normalizedOrigin{}, errors.New("unsupported origin scheme")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || strings.Contains(host, "%") {
		return normalizedOrigin{}, errors.New("invalid origin host")
	}
	port := parsed.Port()
	portNumber, portErr := strconv.Atoi(port)
	if strings.HasSuffix(parsed.Host, ":") || (port != "" && (portErr != nil || strings.HasPrefix(port, "0") || portNumber < 1 || portNumber > 65535)) {
		return normalizedOrigin{}, errors.New("invalid origin port")
	}
	if strings.Contains(parsed.Hostname(), "%") {
		return normalizedOrigin{}, errors.New("IPv6 zone identifiers are not valid origins")
	}
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if ip := net.ParseIP(host); ip != nil && strings.Contains(host, ":") {
		host = ip.String()
	}
	return normalizedOrigin{scheme: scheme, host: host, port: port}, nil
}
