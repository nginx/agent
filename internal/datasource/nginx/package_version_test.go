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
	"strings"
	"testing"
	"time"

	"github.com/nginx/agent/v3/pkg/host/exec/execfakes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testPID           int32 = 1234
	testBinaryVersion       = "1.29.8 (nginx-plus-r37.0.10)"
)

var errPackageQuery = errors.New("package query failed")

func TestPackageVersionResolver_FullVersion(t *testing.T) {
	tests := []struct {
		name          string
		command       string
		output        string
		queryErr      error
		binaryVersion string
		expected      string
		expectedArgs  []string
	}{
		{
			name:          "Test 1: dpkg version is appended",
			command:       "dpkg-query",
			output:        "installed 37.0.10-1~noble",
			binaryVersion: testBinaryVersion,
			expected:      "1.29.8 (nginx-plus-r37.0.10.1)",
			expectedArgs:  []string{"-W", "-f=${db:Status-Status} ${Version}", "nginx-plus"},
		},
		{
			name:          "Test 2: rpm version is appended",
			command:       "rpm",
			output:        "37.0.10-2.el10.ngx",
			binaryVersion: testBinaryVersion,
			expected:      "1.29.8 (nginx-plus-r37.0.10.2)",
			expectedArgs:  []string{"-q", "--qf", "%{VERSION}-%{RELEASE}", "nginx-plus"},
		},
		{
			name:          "Test 3: apk version is appended",
			command:       "apk",
			output:        "nginx-plus-37.0.10-r1 x86_64 {nginx-plus} (custom) [installed]\n",
			binaryVersion: testBinaryVersion,
			expected:      "1.29.8 (nginx-plus-r37.0.10.1)",
			expectedArgs:  []string{"list", "--installed", "nginx-plus"},
		},
		{
			name:          "Test 4: Mismatched release falls back to nginx -v",
			command:       "dpkg-query",
			output:        "installed 37.1.1-1~noble",
			binaryVersion: "1.29.8 (nginx-plus-r37.0.1)",
			expected:      "1.29.8 (nginx-plus-r37.0.1)",
		},
		{
			name:          "Test 5: Package not installed falls back to nginx -v",
			command:       "rpm",
			output:        "package nginx-plus is not installed",
			queryErr:      errPackageQuery,
			binaryVersion: testBinaryVersion,
			expected:      testBinaryVersion,
		},
		{
			name:          "Test 6: Removed dpkg package falls back to nginx -v",
			command:       "dpkg-query",
			output:        "config-files 37.0.10-1~noble",
			binaryVersion: testBinaryVersion,
			expected:      testBinaryVersion,
		},
		{
			name:          "Test 7: Unrecognized package version falls back to nginx -v",
			command:       "apk",
			output:        "",
			binaryVersion: testBinaryVersion,
			expected:      testBinaryVersion,
		},
		{
			name:          "Test 8: No package manager falls back to nginx -v",
			command:       "",
			binaryVersion: testBinaryVersion,
			expected:      testBinaryVersion,
		},
		{
			name:          "Test 9: Releases before r37 are not looked up",
			command:       "dpkg-query",
			output:        "installed 36.0.0-1~noble",
			binaryVersion: "1.29.0 (nginx-plus-r36)",
			expected:      "1.29.0 (nginx-plus-r36)",
		},
		{
			name:          "Test 10: NGINX OSS is not looked up",
			command:       "dpkg-query",
			output:        "installed 37.0.10-1~noble",
			binaryVersion: "1.29.8",
			expected:      "1.29.8",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			executer := newFakePackageManager(test.command, test.output, test.queryErr)
			resolver := NewPackageVersionResolver(executer)

			assert.Equal(t, test.expected, resolver.FullVersion(context.Background(), testPID, test.binaryVersion))

			if test.expectedArgs != nil {
				require.Equal(t, 1, executer.RunCmdCallCount())
				_, command, args := executer.RunCmdArgsForCall(0)
				assert.Equal(t, test.command, command)
				assert.Equal(t, test.expectedArgs, args)
			}
		})
	}
}

func TestPackageVersionResolver_Cache(t *testing.T) {
	ctx := context.Background()

	t.Run("Test 1: Result is cached per process and re-queried for a new process", func(t *testing.T) {
		executer := newFakePackageManager("dpkg-query", "installed 37.0.10-1~noble", nil)
		resolver := NewPackageVersionResolver(executer)

		for range 3 {
			assert.Equal(t, "1.29.8 (nginx-plus-r37.0.10.1)", resolver.FullVersion(ctx, testPID, testBinaryVersion))
		}
		assert.Equal(t, 1, executer.RunCmdCallCount())

		resolver.FullVersion(ctx, testPID+1, testBinaryVersion)
		assert.Equal(t, 2, executer.RunCmdCallCount())
	})

	t.Run("Test 2: Failed lookup is retried after the retry interval", func(t *testing.T) {
		executer := newFakePackageManager("rpm", "", errPackageQuery)
		resolver := NewPackageVersionResolver(executer)
		now := time.Now()
		resolver.now = func() time.Time { return now }

		assert.Equal(t, testBinaryVersion, resolver.FullVersion(ctx, testPID, testBinaryVersion))

		executer.RunCmdReturns(bytes.NewBufferString("37.0.10-1.el10.ngx"), nil)
		assert.Equal(t, testBinaryVersion, resolver.FullVersion(ctx, testPID, testBinaryVersion))
		assert.Equal(t, 1, executer.RunCmdCallCount())

		now = now.Add(packageLookupRetryInterval)
		assert.Equal(t, "1.29.8 (nginx-plus-r37.0.10.1)", resolver.FullVersion(ctx, testPID, testBinaryVersion))
		assert.Equal(t, 2, executer.RunCmdCallCount())

		now = now.Add(packageLookupRetryInterval)
		resolver.FullVersion(ctx, testPID, testBinaryVersion)
		assert.Equal(t, 2, executer.RunCmdCallCount())
	})

	t.Run("Test 3: Mismatch warning is logged once per process", func(t *testing.T) {
		var logs bytes.Buffer
		originalLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(originalLogger) })

		executer := newFakePackageManager("dpkg-query", "installed 37.0.1-1~noble", nil)
		resolver := NewPackageVersionResolver(executer)

		for range 3 {
			assert.Equal(t, testBinaryVersion, resolver.FullVersion(ctx, testPID, testBinaryVersion))
		}
		assert.Equal(t, 1, strings.Count(logs.String(), "NGINX Plus binary and package versions do not match"))
		assert.Contains(t, logs.String(), "package_version=37.0.1-1~noble")
	})
}

// newFakePackageManager returns an executor where only command is installed and returns output/err.
func newFakePackageManager(command, output string, err error) *execfakes.FakeExecInterface {
	executer := &execfakes.FakeExecInterface{}
	executer.FindExecutableStub = func(name string) (string, error) {
		if name == command {
			return "/usr/bin/" + name, nil
		}

		return "", errors.New("not found")
	}
	executer.RunCmdReturns(bytes.NewBufferString(output), err)

	return executer
}
