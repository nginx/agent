/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

package plugins

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/nginx/agent/v2/src/core/config"
	"github.com/rs/cors"
	log "github.com/sirupsen/logrus"
)

// apiRequestGuard protects the Agent API from requests made by web browsers:
//   - Host header check: blocks DNS rebinding, where a web page on attacker.com
//     resolves its own name to 127.0.0.1 so the browser treats the Agent API as
//     same-origin. IP addresses and "localhost" are always accepted, because a
//     rebinding attack can only use a domain name.
//   - Origin check: rejects state-changing requests (e.g. PUT /nginx/config)
//     sent by a browser from another origin, even if CORS would block reading
//     the response.
//
// Requests without an Origin header (curl, scripts, Prometheus) are not
// affected by the Origin check.
type apiRequestGuard struct {
	allowAllOrigins bool
	allowedOrigins  map[string]struct{}
	enforceHost     bool
	allowedHosts    map[string]struct{}
}

func newAPIRequestGuard(apiConfig config.AgentAPI) *apiRequestGuard {
	guard := &apiRequestGuard{
		allowedOrigins: make(map[string]struct{}),
		allowedHosts:   make(map[string]struct{}),
	}

	for _, origin := range apiConfig.AllowedOrigins {
		if origin == "*" {
			guard.allowAllOrigins = true
			continue
		}
		guard.allowedOrigins[normalizeOrigin(origin)] = struct{}{}
	}

	for _, host := range apiConfig.AllowedHosts {
		guard.allowedHosts[normalizeHost(host)] = struct{}{}
	}

	// When the API listens on loopback only, every legitimate client uses
	// localhost or an IP address. When it listens on other addresses and no
	// allowed_hosts are configured, the names remote clients use are unknown,
	// so the Host check is skipped to avoid breaking them.
	guard.enforceHost = len(guard.allowedHosts) > 0 || isLoopbackHost(apiConfig.Host)
	if !guard.enforceHost && apiConfig.Port != 0 {
		log.Warnf("Agent API listens on %q and %s is not set; the Host header check is disabled. "+
			"Set %s to the host names clients use to protect the API against DNS rebinding",
			apiConfig.Host, config.AgentAPIAllowedHosts, config.AgentAPIAllowedHosts)
	}

	return guard
}

// newAPIHandler wraps the Agent API handler with the request guard and CORS.
func newAPIHandler(apiConfig config.AgentAPI, next http.Handler) http.Handler {
	guard := newAPIRequestGuard(apiConfig)

	corsHandler := cors.New(cors.Options{
		AllowedMethods: []string{http.MethodOptions, http.MethodGet, http.MethodPut},
		AllowOriginVaryRequestFunc: func(r *http.Request, origin string) (bool, []string) {
			return guard.isOriginAllowed(origin, r.Host), nil
		},
	}).Handler(next)

	return guard.wrap(corsHandler)
}

func (g *apiRequestGuard) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.isHostAllowed(r.Host) {
			log.Warnf("Agent API: rejected request with Host header %q from %s; add the host name to %s if it is expected",
				r.Host, r.RemoteAddr, config.AgentAPIAllowedHosts)
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}

		if isStateChanging(r.Method) {
			if origin := r.Header.Get("Origin"); origin != "" && !g.isOriginAllowed(origin, r.Host) {
				log.Warnf("Agent API: rejected %s %s from origin %q (%s); add the origin to %s if it is expected",
					r.Method, r.URL.Path, origin, r.RemoteAddr, config.AgentAPIAllowedOrigins)
				http.Error(w, "origin not allowed", http.StatusForbidden)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (g *apiRequestGuard) isHostAllowed(hostHeader string) bool {
	if !g.enforceHost {
		return true
	}

	host := normalizeHost(hostHeader)
	if host == "localhost" || net.ParseIP(host) != nil {
		return true
	}
	_, ok := g.allowedHosts[host]

	return ok
}

// isOriginAllowed accepts same-origin requests, "*" and configured origins.
func (g *apiRequestGuard) isOriginAllowed(origin, hostHeader string) bool {
	if g.allowAllOrigins {
		return true
	}

	normalized := normalizeOrigin(origin)
	if _, ok := g.allowedOrigins[normalized]; ok {
		return true
	}

	u, err := url.Parse(normalized)
	if err != nil || u.Host == "" {
		return false
	}

	return strings.EqualFold(u.Host, hostHeader)
}

func isStateChanging(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func isLoopbackHost(host string) bool {
	host = normalizeHost(host)
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

// normalizeHost returns the lower-case host name of a Host header or address,
// without port, IPv6 brackets or trailing dot.
func normalizeHost(hostport string) string {
	host := strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")

	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func normalizeOrigin(origin string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(origin)), "/")
}
