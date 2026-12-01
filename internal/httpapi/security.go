package httpapi

import (
	"net"
	"net/http"
	"strings"
)

// hostCheck rejects requests whose Host is not a loopback name. This blocks DNS rebinding.
func hostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		switch strings.Trim(host, "[]") {
		case "127.0.0.1", "localhost", "::1":
			next.ServeHTTP(w, r)
		default:
			writeErrorBody(w, http.StatusForbidden, codeForbidden, "host "+r.Host+" is not allowed", "")
		}
	})
}

// crossOrigin rejects writes from other origins with a JSON error.
func crossOrigin(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErrorBody(w, http.StatusForbidden, codeForbidden, "cross-origin request denied", "")
	}))
	return cop.Handler(next)
}
