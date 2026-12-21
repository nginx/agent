// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package nginx

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nginx/agent/v3/pkg/host/exec/execfakes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePackageVersion(t *testing.T) {
	tests := []struct {
		name        string
		manager     packageManager
		version     string
		expected    packageRelease
		expectValid bool
	}{
		{
			name:        "Test 1: Debian confirmed package version format",
			manager:     dpkgManager,
			version:     "37.3.0-1~noble",
			expected:    packageRelease{major: 37, minor: 3, patch: 0, component: "1"},
			expectValid: true,
		},
		{
			name:        "Test 2: RPM candidate format (provisional; not a confirmed Plus fixture)",
			manager:     rpmManager,
			version:     "37.3.0-1.el9.ngx",
			expected:    packageRelease{major: 37, minor: 3, patch: 0, component: "1"},
			expectValid: true,
		},
		{
			name:        "Test 3: Alpine candidate format (provisional; not a confirmed Plus fixture)",
			manager:     apkManager,
			version:     "37.3.0-r1",
			expected:    packageRelease{major: 37, minor: 3, patch: 0, component: "1"},
			expectValid: true,
		},
		{
			name:        "Test 4: Unknown distribution suffix",
			manager:     dpkgManager,
			version:     "37.3.0-1~noble extra",
			expectValid: false,
		},
		{
			name:        "Test 5: Unsupported package version shape",
			manager:     rpmManager,
			version:     "nginx-plus-37.3.0",
			expectValid: false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			release, ok := parsePackageVersion(test.manager, test.version)
			assert.Equal(t, test.expectValid, ok)
			if test.expectValid {
				assert.Equal(t, test.expected, release)
			}
		})
	}
}

func TestPackageVersionResolverFullVersion(t *testing.T) {
	ctx := context.Background()

	t.Run("Test 1: Matching Debian release appends package component", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.0.1-1~noble")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.0.1)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.0.1.1)", version)
	})

	t.Run("Test 2: Numeric release components are compared as integers", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.0.10-1~noble")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.0.10)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.0.10.1)", version)
	})

	t.Run("Test 3: RPM candidate release form (provisional; CI output unconfirmed)", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, rpmManager, true)
		setVersion("37.3.0-1.el9.ngx")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", version)
	})

	t.Run("Test 4: Alpine candidate release form (provisional; CI output unconfirmed)", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, apkManager, true)
		setVersion("37.3.0-r1")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", version)
	})

	t.Run("Test 5: Four-part binary release matches its first three package components", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.0.1-1~noble")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.0.1.1)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.0.1.1)", version)
	})

	t.Run("Test 6: r37.0.10 package does not match r37.0.1 binary", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.0.10-1~noble")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.0.1)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.0.1)", version)
	})

	t.Run("Test 7: r37.0.1 package does not match r37.1.1.1 binary", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.0.1-1~noble")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.1.1.1)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.1.1.1)", version)
	})

	t.Run("Test 8: Different release prefix falls back to binary version", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.1.1-1~noble")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.0.1.1)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.0.1.1)", version)
	})

	t.Run("Test 9: OSS and Plus earlier than r37 skip package lookup", func(t *testing.T) {
		executer := &execfakes.FakeExecInterface{}
		resolver := NewPackageVersionResolver(executer)
		resolver.snapshot = func() packageDBSnapshot {
			return packageDBSnapshot{manager: dpkgManager, identified: true}
		}

		assert.Equal(t, "1.31.8", resolver.FullVersion(ctx, "/missing/nginx", "1.31.8"))
		assert.Equal(t, "1.31.8 (nginx-plus-r36-p8)",
			resolver.FullVersion(ctx, "/missing/nginx", "1.31.8 (nginx-plus-r36-p8)"))
		assert.Equal(t, 0, executer.RunCmdCallCount())
	})

	t.Run("Test 10: Unknown binary release shape silently falls back", func(t *testing.T) {
		executer := &execfakes.FakeExecInterface{}
		resolver := NewPackageVersionResolver(executer)

		version := resolver.FullVersion(ctx, "/missing/nginx", "1.31.8 (nginx-plus-r37.0.1.1.2)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.0.1.1.2)", version)
		assert.Equal(t, 0, executer.RunCmdCallCount())
	})

	t.Run("Test 11: Missing executable path silently falls back", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.0.1-1~noble")

		version := resolver.FullVersion(ctx, filepath.Join(t.TempDir(), "missing-nginx"),
			"1.31.8 (nginx-plus-r37.0.1)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.0.1)", version)
	})

	t.Run("Test 12: Empty package metadata silently falls back without querying", func(t *testing.T) {
		executer := &execfakes.FakeExecInterface{}
		resolver := NewPackageVersionResolver(executer)
		resolver.snapshot = func() packageDBSnapshot { return packageDBSnapshot{} }
		binaryVersion := "1.31.8 (nginx-plus-r37.3.0)"

		version := resolver.FullVersion(ctx, testNginxBinary(t), binaryVersion)

		assert.Equal(t, binaryVersion, version)
		assert.Equal(t, 0, executer.RunCmdCallCount())
	})
}

func TestPackageVersionResolverPackageQueries(t *testing.T) {
	ctx := context.Background()

	t.Run("Test 1: Resolves symlink before package ownership query", func(t *testing.T) {
		resolver, executer, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.3.0-1~noble")
		target := testNginxBinary(t)
		link := filepath.Join(t.TempDir(), "nginx")
		require.NoError(t, os.Symlink(target, link))

		version := resolver.FullVersion(ctx, link, "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", version)
		require.Equal(t, 2, executer.RunCmdCallCount())
		_, command, args := executer.RunCmdArgsForCall(0)
		assert.Equal(t, "dpkg-query", command)
		resolvedTarget, err := filepath.EvalSymlinks(target)
		require.NoError(t, err)
		assert.Equal(t, []string{"-S", resolvedTarget}, args)
		_, command, args = executer.RunCmdArgsForCall(1)
		assert.Equal(t, "dpkg-query", command)
		assert.Equal(t, []string{"-W", "-f=${Version}", "nginx-plus"}, args)
	})

	t.Run("Test 2: Wrong owning package is silently ignored", func(t *testing.T) {
		binaryPath := testNginxBinary(t)
		executer := &execfakes.FakeExecInterface{}
		executer.RunCmdStub = func(_ context.Context, command string, _ ...string) (*bytes.Buffer, error) {
			return bytes.NewBufferString("nginx: " + binaryPath + "\n"), nil
		}
		resolver := NewPackageVersionResolver(executer)
		resolver.snapshot = func() packageDBSnapshot {
			return packageDBSnapshot{manager: dpkgManager, identified: true}
		}

		version := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0)", version)
		assert.Equal(t, 1, executer.RunCmdCallCount())
	})

	t.Run("Test 3: Unsupported query command silently falls back", func(t *testing.T) {
		binaryPath := testNginxBinary(t)
		executer := &execfakes.FakeExecInterface{}
		executer.RunCmdReturns(bytes.NewBuffer(nil), errors.New("not found"))
		resolver := NewPackageVersionResolver(executer)
		resolver.snapshot = func() packageDBSnapshot {
			return packageDBSnapshot{manager: rpmManager, identified: true}
		}

		version := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0)", version)
	})

	t.Run("Test 4: Unknown package version format silently falls back", func(t *testing.T) {
		resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("unrecognized-package-version")

		version := resolver.FullVersion(ctx, testNginxBinary(t), "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0)", version)
	})

	t.Run("Test 5: APK ownership output provides package version", func(t *testing.T) {
		resolver, executer, setVersion := newPackageVersionResolverTest(t, apkManager, true)
		setVersion("37.3.0-r1")
		binaryPath := testNginxBinary(t)

		version := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", version)
		require.Equal(t, 1, executer.RunCmdCallCount())
		resolvedPath, err := filepath.EvalSymlinks(binaryPath)
		require.NoError(t, err)
		_, command, args := executer.RunCmdArgsForCall(0)
		assert.Equal(t, "apk", command)
		assert.Equal(t, []string{"info", "--who-owns", resolvedPath}, args)
	})

	t.Run("Test 6: RPM ownership output includes version and selects nginx-plus owner", func(t *testing.T) {
		resolver, executer, setVersion := newPackageVersionResolverTest(t, rpmManager, true)
		setVersion("37.3.0-1.el9.ngx")
		binaryPath := testNginxBinary(t)

		version := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", version)
		require.Equal(t, 1, executer.RunCmdCallCount())
		resolvedPath, err := filepath.EvalSymlinks(binaryPath)
		require.NoError(t, err)
		_, command, args := executer.RunCmdArgsForCall(0)
		assert.Equal(t, "rpm", command)
		assert.Equal(t, []string{"-qf", "--qf", "%{NAME} %{VERSION}-%{RELEASE}\n", resolvedPath}, args)
	})
}

func TestPackageVersionResolverQueryTimeout(t *testing.T) {
	binaryPath := testNginxBinary(t)
	executer := &execfakes.FakeExecInterface{}
	var deadlines []time.Time
	executer.RunCmdStub = func(ctx context.Context, _ string, args ...string) (*bytes.Buffer, error) {
		deadline, ok := ctx.Deadline()
		assert.True(t, ok)
		assert.LessOrEqual(t, time.Until(deadline), packageQueryTimeout)

		deadlines = append(deadlines, deadline)
		if len(deadlines) == 1 {
			time.Sleep(50 * time.Millisecond)

			return bytes.NewBufferString("nginx-plus: " + args[len(args)-1]), nil
		}

		return bytes.NewBufferString("37.3.0-1~noble"), nil
	}
	resolver := NewPackageVersionResolver(executer)
	resolver.snapshot = func() packageDBSnapshot {
		return packageDBSnapshot{manager: dpkgManager, identified: true}
	}

	version := resolver.FullVersion(context.Background(), binaryPath, "1.31.8 (nginx-plus-r37.3.0)")

	assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", version)
	require.Len(t, deadlines, 2)
	assert.GreaterOrEqual(t, deadlines[1].Sub(deadlines[0]), 40*time.Millisecond)
}

func TestPackageVersionResolverCache(t *testing.T) {
	ctx := context.Background()

	t.Run("Test 1: Package database metadata change triggers re-query", func(t *testing.T) {
		resolver, executer, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.3.0-1~noble")
		state := packageDBSnapshot{manager: dpkgManager, signature: "status-1", identified: true}
		resolver.snapshot = func() packageDBSnapshot { return state }
		binaryPath := testNginxBinary(t)

		first := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		state.signature = "status-2"
		setVersion("37.3.0-2~noble")
		second := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")

		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", first)
		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.2)", second)
		assert.Equal(t, 4, executer.RunCmdCallCount())
	})

	t.Run("Test 2: Unknown database location retries after the retry interval", func(t *testing.T) {
		resolver, executer, setVersion := newPackageVersionResolverTest(t, dpkgManager, false)
		setVersion("37.3.0-1~noble")
		binaryPath := testNginxBinary(t)
		now := time.Now()
		resolver.now = func() time.Time { return now }

		first := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		now = now.Add(packageLookupRetryInterval - time.Second)
		second := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		assert.Equal(t, first, second)
		assert.Equal(t, 2, executer.RunCmdCallCount())

		now = now.Add(time.Second)
		_ = resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		assert.Equal(t, 4, executer.RunCmdCallCount())
	})

	t.Run("Test 3: Transient query failure is retried with unchanged database", func(t *testing.T) {
		resolver, executer, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
		setVersion("37.3.0-1~noble")
		binaryPath := testNginxBinary(t)
		now := time.Now()
		resolver.now = func() time.Time { return now }

		succeed := executer.RunCmdStub
		executer.RunCmdStub = func(context.Context, string, ...string) (*bytes.Buffer, error) {
			return nil, context.DeadlineExceeded
		}
		first := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0)", first)

		executer.RunCmdStub = succeed
		cached := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0)", cached)
		assert.Equal(t, 1, executer.RunCmdCallCount())

		now = now.Add(packageLookupRetryInterval)
		retried := resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		assert.Equal(t, "1.31.8 (nginx-plus-r37.3.0.1)", retried)
		assert.Equal(t, 3, executer.RunCmdCallCount())

		now = now.Add(packageLookupRetryInterval)
		_ = resolver.FullVersion(ctx, binaryPath, "1.31.8 (nginx-plus-r37.3.0)")
		assert.Equal(t, 3, executer.RunCmdCallCount())
	})
}

func TestPackageDBSnapshotStatMetadata(t *testing.T) {
	first := filepath.Join(t.TempDir(), "rpmdb.sqlite")
	second := filepath.Join(t.TempDir(), "Packages")
	require.NoError(t, os.WriteFile(first, []byte("rpm database"), 0o600))

	initial := packageDBSnapshotForFiles(rpmManager, first, second)
	require.True(t, initial.identified)
	assert.Equal(t, rpmManager, initial.manager)

	require.NoError(t, os.WriteFile(second, []byte("legacy rpm database"), 0o600))
	afterSecondFile := packageDBSnapshotForFiles(rpmManager, first, second)
	assert.NotEqual(t, initial.signature, afterSecondFile.signature)

	require.NoError(t, os.WriteFile(first, []byte("updated rpm database contents"), 0o600))
	afterUpdate := packageDBSnapshotForFiles(rpmManager, first, second)
	assert.NotEqual(t, afterSecondFile.signature, afterUpdate.signature)
}

func TestPackageVersionResolverMismatchWarningDedupe(t *testing.T) {
	var logs bytes.Buffer
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(originalLogger) })

	resolver, _, setVersion := newPackageVersionResolverTest(t, dpkgManager, true)
	binaryPath := testNginxBinary(t)
	state := packageDBSnapshot{manager: dpkgManager, signature: "status-1", identified: true}
	resolver.snapshot = func() packageDBSnapshot { return state }

	setVersion("37.0.1-1~noble")
	binaryVersion := "1.31.8 (nginx-plus-r37.0.10)"
	assert.Equal(t, binaryVersion, resolver.FullVersion(context.Background(), binaryPath, binaryVersion))
	assert.Equal(t, binaryVersion, resolver.FullVersion(context.Background(), binaryPath, binaryVersion))
	assert.Equal(t, 1, strings.Count(logs.String(), "NGINX Plus binary and package versions do not match"))

	state.signature = "status-2"
	setVersion("37.0.2-1~noble")
	assert.Equal(t, binaryVersion, resolver.FullVersion(context.Background(), binaryPath, binaryVersion))
	assert.Equal(t, 2, strings.Count(logs.String(), "NGINX Plus binary and package versions do not match"))
	assert.Contains(t, logs.String(), "binary_path")
	assert.Contains(t, logs.String(), "package_version")
}

func newPackageVersionResolverTest(
	t *testing.T,
	manager packageManager,
	identified bool,
) (*PackageVersionResolver, *execfakes.FakeExecInterface, func(string)) {
	t.Helper()

	executer := &execfakes.FakeExecInterface{}
	version := ""
	switch manager {
	case dpkgManager:
		executer.RunCmdStub = dpkgPackageVersionRunCmdStub(&version)
	case rpmManager:
		executer.RunCmdStub = rpmPackageVersionRunCmdStub(&version)
	case apkManager:
		executer.RunCmdStub = apkPackageVersionRunCmdStub(&version)
	}

	resolver := NewPackageVersionResolver(executer)
	resolver.snapshot = func() packageDBSnapshot {
		return packageDBSnapshot{manager: manager, signature: "test-db", identified: identified}
	}

	return resolver, executer, func(value string) { version = value }
}

func dpkgPackageVersionRunCmdStub(version *string) func(context.Context, string, ...string) (*bytes.Buffer, error) {
	return func(_ context.Context, _ string, args ...string) (*bytes.Buffer, error) {
		if len(args) == 2 && args[0] == "-S" {
			return bytes.NewBufferString(nginxPlusPackageName + ": " + args[1] + "\n"), nil
		}

		return bytes.NewBufferString(*version), nil
	}
}

func rpmPackageVersionRunCmdStub(version *string) func(context.Context, string, ...string) (*bytes.Buffer, error) {
	return func(_ context.Context, _ string, args ...string) (*bytes.Buffer, error) {
		if len(args) > 0 && args[0] == "-qf" {
			return bytes.NewBufferString("nginx-common 1.2.3-4\n" +
				nginxPlusPackageName + " " + *version + "\n"), nil
		}

		return bytes.NewBufferString(*version), nil
	}
}

func apkPackageVersionRunCmdStub(version *string) func(context.Context, string, ...string) (*bytes.Buffer, error) {
	return func(_ context.Context, _ string, args ...string) (*bytes.Buffer, error) {
		if len(args) > 1 && args[0] == "info" && args[1] == "--who-owns" {
			return bytes.NewBufferString(args[len(args)-1] + " is owned by " +
				nginxPlusPackageName + "-" + *version), nil
		}

		return bytes.NewBufferString(nginxPlusPackageName + "-" + *version), nil
	}
}

func TestAPKOwnerIsNginxPlus(t *testing.T) {
	const binaryPath = "/usr/sbin/nginx"

	packageName, version, ok := parseAPKOwnerVersion(
		"/usr/sbin/nginx is owned by nginx-plus-37.3.0-r1",
		binaryPath,
	)
	assert.True(t, ok)
	assert.Equal(t, "nginx-plus", packageName)
	assert.Equal(t, "37.3.0-r1", version)

	_, _, ok = parseAPKOwnerVersion(
		"/usr/sbin/nginx is owned by nginx-plus-extra-37.3.0-r1",
		binaryPath,
	)
	assert.False(t, ok)
	_, _, ok = parseAPKOwnerVersion(
		"/usr/sbin/other is owned by nginx-plus-37.3.0-r1",
		binaryPath,
	)
	assert.False(t, ok)
	_, _, ok = parseAPKOwnerVersion(
		"/usr/sbin/nginx owns nginx-plus-37.3.0-r1",
		binaryPath,
	)
	assert.False(t, ok)
}

func TestRPMOwnerVersion(t *testing.T) {
	output := "nginx-common 1.2.3-4\nnginx-plus 37.3.0-1.el9.ngx\n"

	assert.Equal(t, "37.3.0-1.el9.ngx", rpmOwnerVersion(output))
	assert.Empty(t, rpmOwnerVersion("nginx-common 1.2.3-4\n"))
	assert.Empty(t, rpmOwnerVersion("nginx-plus\n"))
}

func testNginxBinary(t *testing.T) string {
	t.Helper()

	binaryPath := filepath.Join(t.TempDir(), "nginx")
	require.NoError(t, os.WriteFile(binaryPath, []byte("nginx"), 0o600))

	return binaryPath
}
