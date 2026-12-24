/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

package grpc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/credentials"

	"github.com/nginx/agent/sdk/v2/tlsutil"
)

func TestSecureDialOptionsWithTLSOptions(t *testing.T) {
	opt, err := SecureDialOptionsWithTLSOptions(false, "", "", "", "", false, tlsutil.Options{MinVersion: tls.VersionTLS13})
	require.NoError(t, err)
	assert.NotNil(t, opt)

	opt, err = SecureDialOptionsWithTLSOptions(true, "", "", "", "", false, tlsutil.Options{MinVersion: tls.VersionTLS13})
	require.NoError(t, err)
	assert.NotNil(t, opt)

	_, err = SecureDialOptionsWithTLSOptions(true, "", "", "/does/not/exist", "", false, tlsutil.Options{})
	require.Error(t, err)
}

func TestTransportCredentialsHandshake(t *testing.T) {
	serverCert, caFile := newTestServerCertificate(t)

	tests := []struct {
		name          string
		server        *tls.Config
		clientOptions tlsutil.Options
		wantVersion   uint16
		wantCurve     tls.CurveID
		wantErr       bool
	}{
		{
			name:        "defaults negotiate TLS 1.3 with X25519MLKEM768",
			server:      &tls.Config{},
			wantVersion: tls.VersionTLS13,
			wantCurve:   tls.X25519MLKEM768,
		},
		{
			name:        "defaults still accept a TLS 1.2 only server",
			server:      &tls.Config{MaxVersion: tls.VersionTLS12},
			wantVersion: tls.VersionTLS12,
		},
		{
			name:          "min version 1.3 rejects a TLS 1.2 only server",
			server:        &tls.Config{MaxVersion: tls.VersionTLS12},
			clientOptions: tlsutil.Options{MinVersion: tls.VersionTLS13},
			wantErr:       true,
		},
		{
			name:          "min version 1.3 connects to a TLS 1.3 server",
			server:        &tls.Config{},
			clientOptions: tlsutil.Options{MinVersion: tls.VersionTLS13},
			wantVersion:   tls.VersionTLS13,
			wantCurve:     tls.X25519MLKEM768,
		},
		{
			name:   "post-quantum only rejects a server without ML-KEM",
			server: &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}},
			clientOptions: tlsutil.Options{
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.SecP384r1MLKEM1024},
			},
			wantErr: true,
		},
		{
			name:   "post-quantum only negotiates the allowed group",
			server: &tls.Config{},
			clientOptions: tlsutil.Options{
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{tls.SecP384r1MLKEM1024},
			},
			wantVersion: tls.VersionTLS13,
			wantCurve:   tls.SecP384r1MLKEM1024,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			serverConfig := tc.server.Clone()
			serverConfig.Certificates = []tls.Certificate{serverCert}
			serverConfig.NextProtos = []string{"h2"}

			state, err := clientHandshake(t, serverConfig, caFile, tc.clientOptions)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantVersion, state.Version)
			if tc.wantCurve != 0 {
				assert.Equal(t, tc.wantCurve, state.CurveID)
			}
		})
	}
}

func clientHandshake(t *testing.T, serverConfig *tls.Config, caFile string, opts tlsutil.Options) (tls.ConnectionState, error) {
	t.Helper()

	listener, err := tls.Listen("tcp", "127.0.0.1:0", serverConfig)
	require.NoError(t, err)
	defer listener.Close()

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_ = conn.(*tls.Conn).Handshake()
	}()

	creds, err := getTransportCredentials("", "", caFile, "localhost", false, opts)
	require.NoError(t, err)

	rawConn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, authInfo, err := creds.ClientHandshake(ctx, "localhost", rawConn)
	if err != nil {
		rawConn.Close()
		return tls.ConnectionState{}, err
	}
	defer conn.Close()

	return authInfo.(credentials.TLSInfo).State, nil
}

func newTestServerCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, caFile
}
