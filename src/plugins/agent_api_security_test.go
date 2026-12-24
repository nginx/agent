/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

package plugins

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nginx/agent/v2/src/core/config"
)

func TestAPIHandler_HostCheck(t *testing.T) {
	tests := []struct {
		name       string
		apiConfig  config.AgentAPI
		host       string
		wantStatus int
	}{
		{name: "loopback bind, localhost", apiConfig: config.AgentAPI{Host: "127.0.0.1"}, host: "localhost:8038", wantStatus: http.StatusOK},
		{name: "loopback bind, localhost with trailing dot", apiConfig: config.AgentAPI{Host: "127.0.0.1"}, host: "LOCALHOST.:8038", wantStatus: http.StatusOK},
		{name: "loopback bind, IPv4", apiConfig: config.AgentAPI{Host: "127.0.0.1"}, host: "127.0.0.1:8038", wantStatus: http.StatusOK},
		{name: "loopback bind, IPv6", apiConfig: config.AgentAPI{Host: "::1"}, host: "[::1]:8038", wantStatus: http.StatusOK},
		{name: "loopback bind, localhost name bind", apiConfig: config.AgentAPI{Host: "localhost"}, host: "localhost", wantStatus: http.StatusOK},
		{name: "loopback bind, rebinding domain rejected", apiConfig: config.AgentAPI{Host: "127.0.0.1"}, host: "attacker.example:8038", wantStatus: http.StatusForbidden},
		{name: "loopback bind, allowed host", apiConfig: config.AgentAPI{Host: "127.0.0.1", AllowedHosts: []string{"Agent.Example.com"}}, host: "agent.example.com:8038", wantStatus: http.StatusOK},
		{name: "wildcard bind without allowed hosts, any name", apiConfig: config.AgentAPI{Host: "0.0.0.0"}, host: "agent1.corp:8038", wantStatus: http.StatusOK},
		{name: "wildcard bind with allowed hosts, listed name", apiConfig: config.AgentAPI{Host: "0.0.0.0", AllowedHosts: []string{"agent1.corp"}}, host: "agent1.corp:8038", wantStatus: http.StatusOK},
		{name: "wildcard bind with allowed hosts, IP address", apiConfig: config.AgentAPI{Host: "0.0.0.0", AllowedHosts: []string{"agent1.corp"}}, host: "10.0.0.5:8038", wantStatus: http.StatusOK},
		{name: "wildcard bind with allowed hosts, other name rejected", apiConfig: config.AgentAPI{Host: "0.0.0.0", AllowedHosts: []string{"agent1.corp"}}, host: "attacker.example:8038", wantStatus: http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			handler := newAPIHandler(tc.apiConfig, okHandler())

			req := httptest.NewRequest(http.MethodGet, "/nginx/", nil)
			req.Host = tc.host
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, tc.wantStatus, rec.Code)
		})
	}
}

func TestAPIHandler_OriginCheck(t *testing.T) {
	tests := []struct {
		name           string
		allowedOrigins []string
		method         string
		origin         string
		wantStatus     int
		wantHandled    bool
	}{
		{name: "PUT without Origin (curl, scripts)", method: http.MethodPut, wantStatus: http.StatusOK, wantHandled: true},
		{name: "PUT from same origin", method: http.MethodPut, origin: "http://127.0.0.1:8038", wantStatus: http.StatusOK, wantHandled: true},
		{name: "PUT from another origin rejected", method: http.MethodPut, origin: "https://attacker.example", wantStatus: http.StatusForbidden},
		{name: "PUT from null origin rejected", method: http.MethodPut, origin: "null", wantStatus: http.StatusForbidden},
		{name: "PUT from allowed origin", allowedOrigins: []string{"https://dashboard.example.com/"}, method: http.MethodPut, origin: "https://Dashboard.example.com", wantStatus: http.StatusOK, wantHandled: true},
		{name: "PUT from any origin with wildcard", allowedOrigins: []string{"*"}, method: http.MethodPut, origin: "https://attacker.example", wantStatus: http.StatusOK, wantHandled: true},
		{name: "GET from another origin is served without CORS headers", method: http.MethodGet, origin: "https://attacker.example", wantStatus: http.StatusOK, wantHandled: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			handled := false
			handler := newAPIHandler(config.AgentAPI{Host: "127.0.0.1", AllowedOrigins: tc.allowedOrigins},
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					handled = true
					w.WriteHeader(http.StatusOK)
				}))

			req := httptest.NewRequest(tc.method, "/nginx/config/", nil)
			req.Host = "127.0.0.1:8038"
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, tc.wantStatus, rec.Code)
			assert.Equal(t, tc.wantHandled, handled)
		})
	}
}

func TestAPIHandler_CORS(t *testing.T) {
	tests := []struct {
		name           string
		allowedOrigins []string
		method         string
		origin         string
		wantAllow      string
	}{
		{name: "preflight from another origin is not allowed by default", method: http.MethodOptions, origin: "https://attacker.example"},
		{name: "GET from another origin gets no CORS header by default", method: http.MethodGet, origin: "https://attacker.example"},
		{name: "preflight from allowed origin", allowedOrigins: []string{"https://dashboard.example.com"}, method: http.MethodOptions, origin: "https://dashboard.example.com", wantAllow: "https://dashboard.example.com"},
		{name: "GET from allowed origin", allowedOrigins: []string{"https://dashboard.example.com"}, method: http.MethodGet, origin: "https://dashboard.example.com", wantAllow: "https://dashboard.example.com"},
		{name: "wildcard keeps the previous behaviour", allowedOrigins: []string{"*"}, method: http.MethodOptions, origin: "https://attacker.example", wantAllow: "https://attacker.example"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			handler := newAPIHandler(config.AgentAPI{Host: "127.0.0.1", AllowedOrigins: tc.allowedOrigins}, okHandler())

			req := httptest.NewRequest(tc.method, "/nginx/config/", nil)
			req.Host = "127.0.0.1:8038"
			req.Header.Set("Origin", tc.origin)
			if tc.method == http.MethodOptions {
				req.Header.Set("Access-Control-Request-Method", http.MethodPut)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, tc.wantAllow, rec.Header().Get("Access-Control-Allow-Origin"))
		})
	}
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}
