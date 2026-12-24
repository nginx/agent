/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

package tlsutil

import (
	"crypto/tls"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMinVersion(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected uint16
		wantErr  bool
	}{
		{name: "empty uses Go default", input: "", expected: 0},
		{name: "TLS 1.2", input: "1.2", expected: tls.VersionTLS12},
		{name: "TLS 1.3", input: "1.3", expected: tls.VersionTLS13},
		{name: "surrounding spaces", input: " 1.3 ", expected: tls.VersionTLS13},
		{name: "TLS 1.1 rejected", input: "1.1", wantErr: true},
		{name: "TLS 1.0 rejected", input: "1.0", wantErr: true},
		{name: "garbage rejected", input: "tls13", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := ParseMinVersion(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "min_version")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestParseCurvePreferences(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected []tls.CurveID
		wantErr  bool
	}{
		{name: "nil uses Go defaults", input: nil, expected: nil},
		{name: "empty strings ignored", input: []string{"", " "}, expected: nil},
		{
			name:     "names are case-insensitive",
			input:    []string{"x25519mlkem768", "SECP384R1MLKEM1024"},
			expected: []tls.CurveID{tls.X25519MLKEM768, tls.SecP384r1MLKEM1024},
		},
		{
			name:     "comma and space separated in one entry",
			input:    []string{"X25519MLKEM768, SecP256r1MLKEM768 X25519"},
			expected: []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.X25519},
		},
		{
			name:     "duplicates removed",
			input:    []string{"X25519", "x25519", "CurveP256"},
			expected: []tls.CurveID{tls.X25519, tls.CurveP256},
		},
		{
			name:  "all supported names",
			input: []string{"CurveP256", "CurveP384", "CurveP521", "X25519", "X25519MLKEM768", "SecP256r1MLKEM768", "SecP384r1MLKEM1024"},
			expected: []tls.CurveID{
				tls.CurveP256, tls.CurveP384, tls.CurveP521, tls.X25519,
				tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024,
			},
		},
		{name: "unknown name rejected", input: []string{"X25519", "Kyber768"}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := ParseCurvePreferences(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "curve_preferences")
				assert.Contains(t, err.Error(), "X25519MLKEM768")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestNewOptions(t *testing.T) {
	opts, err := NewOptions("1.3", []string{"X25519MLKEM768"})
	require.NoError(t, err)
	assert.Equal(t, Options{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}}, opts)

	_, err = NewOptions("1.4", nil)
	require.Error(t, err)

	_, err = NewOptions("1.3", []string{"P256"})
	require.Error(t, err)
}

func TestOptionsApply(t *testing.T) {
	t.Run("zero value leaves config unchanged", func(t *testing.T) {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: "example"}
		Options{}.Apply(cfg)
		assert.Equal(t, uint16(tls.VersionTLS12), cfg.MinVersion)
		assert.Nil(t, cfg.CurvePreferences)
		assert.Equal(t, "example", cfg.ServerName)
	})

	t.Run("sets values and copies curves", func(t *testing.T) {
		curves := []tls.CurveID{tls.X25519MLKEM768}
		cfg := &tls.Config{}
		Options{MinVersion: tls.VersionTLS13, CurvePreferences: curves}.Apply(cfg)
		assert.Equal(t, uint16(tls.VersionTLS13), cfg.MinVersion)
		assert.Equal(t, curves, cfg.CurvePreferences)

		curves[0] = tls.X25519
		assert.Equal(t, tls.X25519MLKEM768, cfg.CurvePreferences[0])
	})

	t.Run("nil config", func(t *testing.T) {
		assert.NotPanics(t, func() { Options{MinVersion: tls.VersionTLS13}.Apply(nil) })
	})
}

func TestIsPostQuantumOnly(t *testing.T) {
	assert.False(t, Options{}.IsPostQuantumOnly())
	assert.False(t, Options{CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.X25519}}.IsPostQuantumOnly())
	assert.True(t, Options{CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.SecP384r1MLKEM1024}}.IsPostQuantumOnly())
}

func TestSupportedCurveNames(t *testing.T) {
	assert.Equal(t, []string{
		"CurveP256", "CurveP384", "CurveP521",
		"SecP256r1MLKEM768", "SecP384r1MLKEM1024", "X25519", "X25519MLKEM768",
	}, SupportedCurveNames())
}
