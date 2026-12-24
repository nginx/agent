/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

package sources

import (
	"crypto/tls"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nginx/agent/v2/src/core/config"
	"github.com/nginx/agent/v2/src/core/metrics"
)

func TestNewNginxPlusHTTPClient(t *testing.T) {
	t.Run("no API config uses a dedicated client with Go defaults", func(t *testing.T) {
		client, err := newNginxPlusHTTPClient(&config.Config{})
		require.NoError(t, err)
		assert.NotSame(t, http.DefaultClient, client)

		transport := client.Transport.(*http.Transport)
		assert.NotSame(t, http.DefaultTransport, transport)
		assert.Equal(t, uint16(0), transport.TLSClientConfig.MinVersion)
		assert.Nil(t, transport.TLSClientConfig.CurvePreferences)
		assert.NotNil(t, transport.Proxy, "settings of http.DefaultTransport are kept")
	})

	t.Run("TLS options are applied without a CA", func(t *testing.T) {
		client, err := newNginxPlusHTTPClient(&config.Config{Nginx: config.Nginx{API: &config.NginxAPI{
			TLS: config.TLSConfig{MinVersion: "1.3", CurvePreferences: []string{"X25519MLKEM768"}},
		}}})
		require.NoError(t, err)

		tlsConfig := client.Transport.(*http.Transport).TLSClientConfig
		assert.Equal(t, uint16(tls.VersionTLS13), tlsConfig.MinVersion)
		assert.Equal(t, []tls.CurveID{tls.X25519MLKEM768}, tlsConfig.CurvePreferences)
		defaultTLSConfig := http.DefaultTransport.(*http.Transport).TLSClientConfig
		if defaultTLSConfig != nil {
			assert.NotSame(t, defaultTLSConfig, tlsConfig)
			assert.Equal(t, uint16(0), defaultTLSConfig.MinVersion, "http.DefaultTransport must not be modified")
			assert.Nil(t, defaultTLSConfig.CurvePreferences, "http.DefaultTransport must not be modified")
		}
	})

	t.Run("invalid TLS options", func(t *testing.T) {
		_, err := newNginxPlusHTTPClient(&config.Config{Nginx: config.Nginx{API: &config.NginxAPI{
			TLS: config.TLSConfig{MinVersion: "1.1"},
		}}})
		require.Error(t, err)
		assert.Nil(t, NewNginxPlus(&metrics.CommonDim{}, "nginx", "plus", "", 6, &config.Config{Nginx: config.Nginx{API: &config.NginxAPI{
			TLS: config.TLSConfig{CurvePreferences: []string{"P256"}},
		}}}))
	})
}

func TestNginxPlusHTTPClientHandshake(t *testing.T) {
	tests := []struct {
		name         string
		server       *tls.Config
		minVersion   string
		curves       []string
		wantErr      bool
		wantVersion  uint16
		wantCurve    tls.CurveID
		checkCurveID bool
	}{
		{
			name:         "defaults negotiate X25519MLKEM768",
			server:       &tls.Config{},
			wantVersion:  tls.VersionTLS13,
			wantCurve:    tls.X25519MLKEM768,
			checkCurveID: true,
		},
		{
			name:        "defaults accept a TLS 1.2 only server",
			server:      &tls.Config{MaxVersion: tls.VersionTLS12},
			wantVersion: tls.VersionTLS12,
		},
		{
			name:       "min version 1.3 rejects a TLS 1.2 only server",
			server:     &tls.Config{MaxVersion: tls.VersionTLS12},
			minVersion: "1.3",
			wantErr:    true,
		},
		{
			name:       "post-quantum only rejects a server without ML-KEM",
			server:     &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}},
			minVersion: "1.3",
			curves:     []string{"X25519MLKEM768"},
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			states := make(chan tls.ConnectionState, 1)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				states <- *r.TLS
			}))
			server.TLS = tc.server
			server.StartTLS()
			defer server.Close()

			caDir := t.TempDir()
			caFile := filepath.Join(caDir, "ca.pem")
			require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600))

			client, err := newNginxPlusHTTPClient(&config.Config{
				AllowedDirectoriesMap: map[string]struct{}{caDir: {}},
				Nginx: config.Nginx{API: &config.NginxAPI{
					TLS: config.TLSConfig{Ca: caFile, MinVersion: tc.minVersion, CurvePreferences: tc.curves},
				}},
			})
			require.NoError(t, err)

			resp, err := client.Get(server.URL)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			defer resp.Body.Close()

			state := <-states
			assert.Equal(t, tc.wantVersion, state.Version)
			if tc.checkCurveID {
				assert.Equal(t, tc.wantCurve, state.CurveID)
			}
		})
	}
}
