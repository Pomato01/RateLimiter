package server

import (
	"net"
	"net/http"
)

// NewResolver maps API keys to tiers. Requests with no key, or an unknown
// key, fall back to the anonymous policy, keyed by client IP.
func NewResolver(apiKeys map[string]string, tiers map[string]Policy, anon Policy) Resolver {
	return func(r *http.Request) (string, Policy) {
		if k := r.Header.Get("X-API-Key"); k != "" {
			if tier, ok := apiKeys[k]; ok {
				if p, ok := tiers[tier]; ok {
					return k, p
				}
			}
		}
		return clientIP(r), anon
	}
}

// Uses RemoteAddr only. X-Forwarded-For is spoofable unless you sit behind
// a proxy you trust, so it is deliberately ignored here.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
