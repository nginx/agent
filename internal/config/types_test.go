// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTypes_isAllowedDir(t *testing.T) {
	tests := []struct {
		name        string
		filePath    string
		allowedDirs []string
		allowed     bool
	}{
		{
			name:    "Test 1: File is in allowed directory",
			allowed: true,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/etc/nginx/nginx.conf",
		},
		{
			name:    "Test 2: File is in allowed directory with hyphen",
			allowed: true,
			allowedDirs: []string{
				"/etc/nginx-agent",
			},
			filePath: "/etc/nginx-agent/nginx.conf",
		},
		{
			name:    "Test 3: File exists and is in a subdirectory of allowed directory",
			allowed: true,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/etc/nginx/conf.d/nginx.conf",
		},
		{
			name:    "Test 4: File exists and is outside allowed directory",
			allowed: false,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/etc/test/nginx.conf",
		},
		{
			name:    "Test 5: File does not exist but is in allowed directory",
			allowed: true,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/etc/nginx/idontexist.conf",
		},
		{
			name:    "Test 6: Test File does not exist and is outside allowed directory",
			allowed: false,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/not-nginx-test/idontexist.conf",
		},
		{
			name:    "Test 7: Prefix match not allowed",
			allowed: false,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/etc/nginx-test/nginx.conf",
		},
		{
			name:    "Test 8: Empty allowed directories",
			allowed: false,
			allowedDirs: []string{
				"",
			},
			filePath: "/etc/nginx/nginx.conf",
		},
		{
			name:    "Test 9: Multiple allowed directories, file in one of them",
			allowed: true,
			allowedDirs: []string{
				"/etc/nginx",
				"/usr/local/nginx",
			},
			filePath: "/usr/local/nginx/nginx.conf",
		},
		{
			name:    "Test 10: Multiple allowed directories, file not in any of them",
			allowed: false,
			allowedDirs: []string{
				"/etc/nginx",
				"/usr/local/nginx",
			},
			filePath: "/opt/nginx/nginx.conf",
		},
		{
			name:    "Test 11: Path is root directory, not in allowed directories",
			allowed: false,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/",
		},
		{
			name:    "Test 12: File is in directory nested 5 levels deep within allowed directory",
			allowed: true,
			allowedDirs: []string{
				"/etc/nginx",
			},
			filePath: "/etc/nginx/level1/level2/level3/level4/nginx.conf",
		},
		{
			name:    "Test 13: Root directory is allowed, file in subdirectory",
			allowed: true,
			allowedDirs: []string{
				"/",
			},
			filePath: "/etc/nginx/nginx.conf",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := isAllowedDir(test.filePath, test.allowedDirs)
			require.Equal(t, test.allowed, result)
		})
	}
}

func TestTypes_isAllowedDir_Symlinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	allowed := filepath.Join(root, "allowed")
	outside := filepath.Join(root, "outside")
	mount := filepath.Join(allowed, "mount")

	require.NoError(t, os.MkdirAll(filepath.Join(mount, "..2026_data"), 0o750))
	require.NoError(t, os.MkdirAll(outside, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.conf"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(mount, "..2026_data", "tls.crt"), nil, 0o600))

	symlinks := map[string]string{
		filepath.Join(allowed, "file.conf"):     filepath.Join(outside, "secret.conf"),
		filepath.Join(allowed, "dir"):           outside,
		filepath.Join(allowed, "dangling.conf"): filepath.Join(outside, "new.conf"),
		filepath.Join(allowed, "relative.conf"): "../outside/new.conf",
		filepath.Join(allowed, "dangling_dir"):  filepath.Join(outside, "newdir"),
		filepath.Join(allowed, "loop.conf"):     filepath.Join(allowed, "loop.conf"),
		filepath.Join(mount, "..data"):          "..2026_data",
		filepath.Join(mount, "tls.crt"):         "..data/tls.crt",
		filepath.Join(root, "linked_allowed"):   allowed,
		filepath.Join(outside, "into_allowed"):  allowed,
	}
	for link, target := range symlinks {
		require.NoError(t, os.Symlink(target, link))
	}

	tests := []struct {
		name       string
		allowedDir string
		filePath   string
		allowed    bool
	}{
		{"Test 1: File symlink escaping", allowed, allowed + "/file.conf", false},
		{"Test 2: File under directory symlink escaping", allowed, allowed + "/dir/secret.conf", false},
		{"Test 3: New file under directory symlink escaping", allowed, allowed + "/dir/a/new.conf", false},
		{"Test 4: Dangling symlink escaping", allowed, allowed + "/dangling.conf", false},
		{"Test 5: Relative dangling symlink escaping", allowed, allowed + "/relative.conf", false},
		{"Test 6: Symlink loop", allowed, allowed + "/loop.conf", false},
		{"Test 7: Kubernetes style mount", allowed, mount + "/tls.crt", true},
		{"Test 8: New file in allowed directory", allowed, allowed + "/a/new.conf", true},
		{"Test 9: Allowed directory is a symlink", root + "/linked_allowed", root + "/linked_allowed/a.conf", true},
		{"Test 10: Symlink outside pointing inside", allowed, outside + "/into_allowed/a.conf", false},
		{"Test 11: New file under dangling directory symlink", allowed, allowed + "/dangling_dir/new.conf", false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.allowed, isAllowedDir(test.filePath, []string{test.allowedDir}))
		})
	}
}
