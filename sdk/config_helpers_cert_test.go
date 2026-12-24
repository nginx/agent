/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

package sdk

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nginx/agent/sdk/v2/proto"
	"github.com/nginx/agent/sdk/v2/zip"
)

func TestUpdateNginxConfigWithCert_PrivateKeys(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: newTestCertificate(t, rsaKey)})

	pkcs8Key, err := x509.MarshalPKCS8PrivateKey(ecKey)
	require.NoError(t, err)
	ecDER, err := x509.MarshalECPrivateKey(ecKey)
	require.NoError(t, err)

	tests := []struct {
		name       string
		contents   []byte
		wantUpload bool
	}{
		{
			name:       "certificate only is uploaded",
			contents:   certPEM,
			wantUpload: true,
		},
		{
			name:       "certificate chain is uploaded",
			contents:   append(append([]byte{}, certPEM...), certPEM...),
			wantUpload: true,
		},
		{
			name:     "certificate with PKCS#1 RSA key is not uploaded",
			contents: append(append([]byte{}, certPEM...), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)})...),
		},
		{
			name:     "certificate with SEC 1 EC key is not uploaded",
			contents: append(append([]byte{}, certPEM...), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER})...),
		},
		{
			name:     "certificate with PKCS#8 key is not uploaded",
			contents: append(append([]byte{}, certPEM...), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8Key})...),
		},
		{
			name:     "certificate with encrypted PKCS#8 key is not uploaded",
			contents: append(append([]byte{}, certPEM...), pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte("encrypted")})...),
		},
		{
			name: "key between certificates is not uploaded",
			contents: append(append(append([]byte{}, certPEM...),
				pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8Key})...), certPEM...),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			certFile := filepath.Join(dir, "server.pem")
			require.NoError(t, os.WriteFile(certFile, tc.contents, 0o600))

			nginxConfig := &proto.NginxConfig{Ssl: &proto.SslCertificates{}}
			aux, err := zip.NewWriter(dir)
			require.NoError(t, err)
			directoryMap := newDirectoryMap()

			err = updateNginxConfigWithCert("ssl_certificate", certFile, nginxConfig, aux, dir,
				directoryMap, map[string]struct{}{dir: {}}, map[string]*x509.Certificate{})
			require.NoError(t, err)

			require.Len(t, nginxConfig.GetSsl().GetSslCerts(), 1, "certificate metadata is always reported")
			assert.Equal(t, certFile, nginxConfig.GetSsl().GetSslCerts()[0].GetFileName())
			assert.Equal(t, "SHA-256", nginxConfig.GetSsl().GetSslCerts()[0].GetFingerprintAlgorithm())

			assert.Equal(t, tc.wantUpload, zipContains(t, aux, certFile), "aux upload")
			_, inDirectoryMap := directoryMap.paths[dir]
			assert.Equal(t, tc.wantUpload, inDirectoryMap, "directory map")
		})
	}
}

func TestFileContainsPrivateKey(t *testing.T) {
	dir := t.TempDir()

	_, err := fileContainsPrivateKey(filepath.Join(dir, "missing.pem"))
	require.Error(t, err)

	notPEM := filepath.Join(dir, "not.pem")
	require.NoError(t, os.WriteFile(notPEM, []byte("not a pem file"), 0o600))
	hasKey, err := fileContainsPrivateKey(notPEM)
	require.NoError(t, err)
	assert.False(t, hasKey)
}

func zipContains(t *testing.T, aux *zip.Writer, file string) bool {
	t.Helper()

	zipped, err := aux.Proto()
	require.NoError(t, err)
	reader, err := zip.NewReader(zipped)
	require.NoError(t, err)

	found := false
	reader.RangeFileReaders(func(err error, path string, _ os.FileMode, r io.Reader) bool {
		require.NoError(t, err)
		if path == file {
			found = true
		}
		return true
	})

	return found
}

func newTestCertificate(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "example.com"},
		DNSNames:     []string{"example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	return der
}
