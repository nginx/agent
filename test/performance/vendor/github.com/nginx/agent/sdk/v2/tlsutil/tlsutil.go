/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

// Package tlsutil parses and applies the optional TLS hardening settings
// (minimum protocol version and key exchange groups) shared by the agent's
// outbound TLS clients.
package tlsutil

import (
	"crypto/tls"
	"fmt"
	"sort"
	"strings"
)

const (
	// MinVersion12 is the TLS 1.2 value accepted by ParseMinVersion.
	MinVersion12 = "1.2"
	// MinVersion13 is the TLS 1.3 value accepted by ParseMinVersion.
	MinVersion13 = "1.3"
)

var curvesByName = map[string]tls.CurveID{
	"curvep256":          tls.CurveP256,
	"curvep384":          tls.CurveP384,
	"curvep521":          tls.CurveP521,
	"x25519":             tls.X25519,
	"x25519mlkem768":     tls.X25519MLKEM768,
	"secp256r1mlkem768":  tls.SecP256r1MLKEM768,
	"secp384r1mlkem1024": tls.SecP384r1MLKEM1024,
}

var postQuantumCurves = map[tls.CurveID]bool{
	tls.X25519MLKEM768:     true,
	tls.SecP256r1MLKEM768:  true,
	tls.SecP384r1MLKEM1024: true,
}

// Options holds TLS client settings. The zero value leaves a tls.Config
// unchanged, which keeps Go's defaults.
type Options struct {
	// MinVersion is a tls.VersionTLS* constant, or 0 for the Go default.
	MinVersion uint16
	// CurvePreferences restricts the key exchange groups the client offers.
	// Go ignores the order of this list; it is an allow-list only.
	CurvePreferences []tls.CurveID
}

// NewOptions parses a minimum version ("", "1.2" or "1.3") and a list of key
// exchange group names into Options.
func NewOptions(minVersion string, curvePreferences []string) (Options, error) {
	version, err := ParseMinVersion(minVersion)
	if err != nil {
		return Options{}, err
	}

	curves, err := ParseCurvePreferences(curvePreferences)
	if err != nil {
		return Options{}, err
	}

	return Options{MinVersion: version, CurvePreferences: curves}, nil
}

// Apply sets the configured values on tlsConfig. Fields that are not set in
// Options are left unchanged.
func (o Options) Apply(tlsConfig *tls.Config) {
	if tlsConfig == nil {
		return
	}
	if o.MinVersion != 0 {
		tlsConfig.MinVersion = o.MinVersion
	}
	if len(o.CurvePreferences) > 0 {
		tlsConfig.CurvePreferences = append([]tls.CurveID(nil), o.CurvePreferences...)
	}
}

// IsPostQuantumOnly reports whether CurvePreferences is non-empty and contains
// only hybrid post-quantum (ML-KEM) groups.
func (o Options) IsPostQuantumOnly() bool {
	if len(o.CurvePreferences) == 0 {
		return false
	}
	for _, curve := range o.CurvePreferences {
		if !postQuantumCurves[curve] {
			return false
		}
	}
	return true
}

// ParseMinVersion converts "1.2" or "1.3" to the matching tls.VersionTLS*
// constant. An empty string returns 0, meaning the Go default.
func ParseMinVersion(minVersion string) (uint16, error) {
	switch strings.TrimSpace(minVersion) {
	case "":
		return 0, nil
	case MinVersion12:
		return tls.VersionTLS12, nil
	case MinVersion13:
		return tls.VersionTLS13, nil
	default:
		return 0, fmt.Errorf("invalid TLS min_version %q: supported values are %q and %q",
			minVersion, MinVersion12, MinVersion13)
	}
}

// ParseCurvePreferences converts key exchange group names (case-insensitive)
// to tls.CurveID values. Each entry may hold several names separated by commas
// or whitespace. Duplicates are removed. An empty list returns nil, meaning
// the Go defaults.
func ParseCurvePreferences(names []string) ([]tls.CurveID, error) {
	var curves []tls.CurveID
	seen := make(map[tls.CurveID]bool)

	for _, entry := range names {
		fields := strings.FieldsFunc(entry, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
		})
		for _, name := range fields {
			curve, ok := curvesByName[strings.ToLower(name)]
			if !ok {
				return nil, fmt.Errorf("invalid TLS curve_preferences value %q: supported values are %s",
					name, strings.Join(SupportedCurveNames(), ", "))
			}
			if !seen[curve] {
				seen[curve] = true
				curves = append(curves, curve)
			}
		}
	}

	return curves, nil
}

// SupportedCurveNames returns the accepted key exchange group names, sorted.
func SupportedCurveNames() []string {
	names := make([]string, 0, len(curvesByName))
	for _, curve := range curvesByName {
		names = append(names, curve.String())
	}
	sort.Strings(names)
	return names
}
