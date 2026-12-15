// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encodeEvents(t *testing.T, events []testEvent) string {
	t.Helper()

	var sb strings.Builder
	for _, ev := range events {
		data, err := json.Marshal(ev)
		require.NoError(t, err)
		sb.Write(data)
		sb.WriteByte('\n')
	}

	return sb.String()
}

func TestReportCollector_PassSkipFailWithContainerLogs(t *testing.T) {
	const (
		pkgInstall = "github.com/nginx/agent/v3/test/integration/installuninstall"
		pkgLess    = "github.com/nginx/agent/v3/test/integration/nginxless"
		pkgMetrics = "github.com/nginx/agent/v3/test/integration/metrics"
	)

	input := "mkdir -p /workspace/build/mock-management-plane-grpc\n" + encodeEvents(t, []testEvent{
		{Action: "run", Package: pkgInstall, Test: "TestInstallUninstall"},
		{
			Action:  actionOutput,
			Package: pkgInstall,
			Test:    "TestInstallUninstall",
			Output:  "=== RUN   TestInstallUninstall\n",
		},
		{
			Action:  actionOutput,
			Package: pkgInstall,
			Test:    "TestInstallUninstall",
			Output: "    install_uninstall_test.go:92: \n" +
				"\tError Trace:\tinstall_uninstall_test.go:173\n\tError: Not equal\n",
		},
		{
			Action:  actionOutput,
			Package: pkgInstall,
			Test:    "TestInstallUninstall",
			Output: "    install_uninstall_test.go:96: " +
				"======================== Logging Agent Container Logs ========================\n",
		},
		{
			Action:  actionOutput,
			Package: pkgInstall,
			Test:    "TestInstallUninstall",
			Output:  "    install_uninstall_test.go:96: \x1b[91mlevel=ERROR msg=\"boom\"\x1b[0m\n",
		},
		{Action: actionFail, Package: pkgInstall, Test: "TestInstallUninstall", Elapsed: 12.5},
		{Action: actionFail, Package: pkgInstall, Elapsed: 12.6},
		{Action: "run", Package: pkgLess, Test: "TestNginxLess"},
		{
			Action:  actionOutput,
			Package: pkgLess,
			Test:    "TestNginxLess",
			Output:  "    nginx_less_test.go:21: Running tests\n",
		},
		{Action: actionPass, Package: pkgLess, Test: "TestNginxLess", Elapsed: 5.2},
		{Action: actionPass, Package: pkgLess, Elapsed: 5.3},
		{Action: "run", Package: pkgMetrics, Test: "TestMetricsSkipped"},
		{Action: actionSkip, Package: pkgMetrics, Test: "TestMetricsSkipped", Elapsed: 0.0},
	})

	var out bytes.Buffer
	collector := newReportCollector(&out, true, "")
	require.NoError(t, collector.process(strings.NewReader(input)))

	console := out.String()
	assert.Contains(t, console, "::error::FAIL installuninstall/TestInstallUninstall (12.5s)")
	assert.Contains(t, console, "Error: Not equal")
	assert.Contains(t, console, "::group::Agent Container Logs (TestInstallUninstall)")
	assert.Contains(t, console, "::group::PASS nginxless/TestNginxLess (5.2s)")
	assert.Contains(t, console, "SKIP metrics/TestMetricsSkipped (0.0s)")
	assert.Contains(t, console, "::group::Setup / command output")

	var localOut bytes.Buffer
	localCollector := newReportCollector(&localOut, false, "")
	require.NoError(t, localCollector.process(strings.NewReader(input)))
	assert.Contains(t, localOut.String(), "FAIL installuninstall/TestInstallUninstall (12.5s)")
	assert.Contains(t, localOut.String(), "--- Agent Container Logs (TestInstallUninstall) ---")
	assert.Contains(t, localOut.String(), "boom")
	assert.NotContains(t, localOut.String(), "::group::")

	summary := collector.renderSummary("integration-tests (ubuntu-24.04)")
	assert.Contains(t, summary, "### ❌ integration-tests (ubuntu-24.04) — 1 failed, 1 passed, 1 skipped")
	assert.Contains(t, summary, "<details open>\n<summary>❌ <code>TestInstallUninstall</code> (12.5s)</summary>")
	assert.Contains(t, summary, "<summary>📋 Agent Container Logs (<code>TestInstallUninstall</code>)</summary>")
	assert.Contains(t, summary, `level=ERROR msg="boom"`)
	assert.NotContains(t, summary, "\x1b[91m")
	assert.Contains(t, summary, "<summary>✅ Passed tests (1)</summary>")
	assert.Contains(t, summary, "<summary>⏭️ Skipped tests (1)</summary>")
}

func TestReportCollector_SuiteSubtestFailureAndParentTeardownLogs(t *testing.T) {
	const pkgMP = "github.com/nginx/agent/v3/test/integration/managementplane"

	input := encodeEvents(t, []testEvent{
		{Action: "run", Package: pkgMP, Test: "TestConfigApplySuite"},
		{Action: "run", Package: pkgMP, Test: "TestConfigApplySuite/TestValidConfig"},
		{Action: actionPass, Package: pkgMP, Test: "TestConfigApplySuite/TestValidConfig", Elapsed: 3.1},
		{Action: "run", Package: pkgMP, Test: "TestConfigApplySuite/TestInvalidConfig"},
		{
			Action:  actionOutput,
			Package: pkgMP,
			Test:    "TestConfigApplySuite/TestInvalidConfig",
			Output:  "    config_apply_test.go:100: Error: wrong status\n",
		},
		{Action: actionFail, Package: pkgMP, Test: "TestConfigApplySuite/TestInvalidConfig", Elapsed: 4.2},
		{
			Action:  actionOutput,
			Package: pkgMP,
			Test:    "TestConfigApplySuite",
			Output: "    config_apply_test.go:63: " +
				"======================== Logging Mock Management Container Logs ========================\n",
		},
		{
			Action:  actionOutput,
			Package: pkgMP,
			Test:    "TestConfigApplySuite",
			Output:  "    config_apply_test.go:63: mock server log line\n",
		},
		{Action: actionFail, Package: pkgMP, Test: "TestConfigApplySuite", Elapsed: 8.0},
		{Action: actionFail, Package: pkgMP, Elapsed: 8.1},
	})

	var out bytes.Buffer
	collector := newReportCollector(&out, true, "")
	require.NoError(t, collector.process(strings.NewReader(input)))

	summary := collector.renderSummary("integration-tests (alpine-3.24)")
	assert.Contains(t, summary, "### ❌ integration-tests (alpine-3.24) — 1 failed, 1 passed, 0 skipped")
	assert.Contains(t, summary, "`TestConfigApplySuite/TestInvalidConfig`")
	expectedLogsSummary := "<summary>📋 Mock Management Container Logs " +
		"(<code>TestConfigApplySuite</code>)</summary>"
	assert.Contains(t, summary, expectedLogsSummary)
	assert.Contains(t, summary, "mock server log line")
	assert.Equal(t, 1, strings.Count(out.String(), "::error::"))
}

func TestReportCollector_BuildFailureAndRawFallback(t *testing.T) {
	const pkgMetrics = "github.com/nginx/agent/v3/test/integration/metrics"

	input := encodeEvents(t, []testEvent{
		{Action: actionBuildOutput, Package: pkgMetrics, Output: "metrics_test.go:10: undefined: foo\n"},
		{Action: actionBuildFail, Package: pkgMetrics},
	})

	var out bytes.Buffer
	collector := newReportCollector(&out, true, "")
	require.NoError(t, collector.process(strings.NewReader(input)))

	assert.Contains(t, out.String(), "::error::BUILD FAIL metrics")
	summary := collector.renderSummary("oss-metrics-tests")
	assert.Contains(t, summary, "### ❌ oss-metrics-tests — 0 failed, 0 passed, 0 skipped")
	assert.Contains(t, summary, "Build failure: <code>metrics</code>")
	assert.Contains(t, summary, "undefined: foo")

	var rawOut bytes.Buffer
	rawCollector := newReportCollector(&rawOut, false, "")
	rawErr := "make: *** [Makefile:175: integration-test] Error 2\n"
	require.NoError(t, rawCollector.process(strings.NewReader(rawErr)))
	assert.Contains(t, rawOut.String(), "Error 2")
	assert.Contains(t, rawCollector.renderSummary("integration-tests"), "Command output (no tests recorded)")
}

func TestReportCollector_DashboardResultsAndLogs(t *testing.T) {
	const pkgMP = "github.com/nginx/agent/v3/test/integration/managementplane"

	resultsDir := t.TempDir()
	start := time.Date(2026, 12, 10, 16, 32, 20, 0, time.UTC)
	end := start.Add(6 * time.Second)

	input := encodeEvents(t, []testEvent{
		{Time: start, Action: actionRun, Package: pkgMP, Test: "TestSuite"},
		{Time: start, Action: actionRun, Package: pkgMP, Test: "TestSuite/TestSub"},
		{
			Time:    start.Add(time.Second),
			Action:  actionOutput,
			Package: pkgMP,
			Test:    "TestSuite/TestSub",
			Output:  "    suite_test.go:40: Error Trace: suite_test.go:40\n",
		},
		{Time: end, Action: actionFail, Package: pkgMP, Test: "TestSuite/TestSub", Elapsed: 6.0},
		{
			Time:    end,
			Action:  actionOutput,
			Package: pkgMP,
			Test:    "TestSuite",
			Output:  "        time=2026-12-10T16:32:21.123Z level=INFO msg=\"Agent connected\" server=command\n",
		},
		{Time: end, Action: actionFail, Package: pkgMP, Test: "TestSuite", Elapsed: 6.0},
	})

	var out bytes.Buffer
	collector := newReportCollector(&out, true, resultsDir)
	require.NoError(t, collector.process(strings.NewReader(input)))

	subResultBytes, err := os.ReadFile(filepath.Join(resultsDir, "TestSuite", "TestSub", "result.json"))
	require.NoError(t, err)

	var subResult dashboardResult
	require.NoError(t, json.Unmarshal(subResultBytes, &subResult))
	assert.Equal(t, start.Format(time.RFC3339Nano), subResult.StartAt)
	assert.Equal(t, end.Format(time.RFC3339Nano), subResult.EndAt)
	assert.Equal(t, 6, subResult.DurationSeconds)
	assert.Equal(t, "fail", subResult.Result)
	assert.Contains(t, subResult.Msg, "Error Trace: suite_test.go:40")

	logBytes, err := os.ReadFile(filepath.Join(resultsDir, "TestSuite", "test.log"))
	require.NoError(t, err)

	var logEntry map[string]string
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(logBytes), &logEntry))
	assert.Equal(t, "2026-12-10T16:32:21.123Z", logEntry["time"])
	assert.Equal(t, "INFO", logEntry["level"])
	assert.Equal(t, "Agent connected", logEntry["msg"])
	assert.Equal(t, "command", logEntry["server"])
}

func TestReportCollector_InstalledVersions(t *testing.T) {
	const pkgMP = "github.com/nginx/agent/v3/test/integration/managementplane"
	versionLine := "    test_containers_utils.go:47: Installed versions: " +
		"nginx/1.29.3 (nginx-plus-r37), nginx-agent v3.6.0-SNAPSHOT-abc123\n"

	input := encodeEvents(t, []testEvent{
		{Action: actionRun, Package: pkgMP, Test: "TestSuiteA"},
		{Action: actionOutput, Package: pkgMP, Test: "TestSuiteA", Output: versionLine},
		{Action: actionPass, Package: pkgMP, Test: "TestSuiteA", Elapsed: 1},
		{Action: actionRun, Package: pkgMP, Test: "TestSuiteB"},
		{Action: actionOutput, Package: pkgMP, Test: "TestSuiteB", Output: versionLine},
		{Action: actionPass, Package: pkgMP, Test: "TestSuiteB", Elapsed: 1},
	})

	collector := newReportCollector(&bytes.Buffer{}, true, "")
	require.NoError(t, collector.process(strings.NewReader(input)))

	summary := collector.renderSummary("integration-tests")
	expected := "**Installed:** `nginx/1.29.3 (nginx-plus-r37), nginx-agent v3.6.0-SNAPSHOT-abc123`"
	assert.Equal(t, 1, strings.Count(summary, expected))
}

func TestTruncateTailAndCodeFence(t *testing.T) {
	long := strings.Repeat("line\n", 100)
	truncated := truncateTail(long, 30)
	assert.Contains(t, truncated, "truncated")
	assert.True(t, strings.HasSuffix(truncated, "line\n"))

	assert.Equal(t, "~~~~", codeFence("plain text"))
	assert.Equal(t, "~~~~~", codeFence("contains ~~~~ fence"))
}
