// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
)

const (
	actionPass        = "pass"
	actionFail        = "fail"
	actionSkip        = "skip"
	actionOutput      = "output"
	actionBuildOutput = "build-output"
	actionBuildFail   = "build-fail"

	scannerInitBufSize     = 64 * 1024
	scannerMaxBufSize      = 10 * 1024 * 1024
	maxDetailChars         = 16 * 1024
	maxLogSectionChars     = 32 * 1024
	maxSummaryBytes        = 512 * 1024
	logSectionMatchGroups  = 2
	summaryFilePermissions = 0o600
	detailsOpenTag         = "<details open>"
	detailsClosedTag       = "<details>"
)

var (
	logSectionPattern = regexp.MustCompile(`={10,}\s*Logging\s+(.+?)\s+Logs\s*={10,}`)
	ansiPattern       = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
)

type testEvent struct {
	Action  string  `json:"Action"`
	Package string  `json:"Package"`
	Test    string  `json:"Test"`
	Output  string  `json:"Output"`
	Elapsed float64 `json:"Elapsed"`
}

type testKey struct {
	pkg  string
	name string
}

type logSection struct {
	title string
	body  string
}

type testRecord struct {
	rawOutput   strings.Builder
	pkg         string
	name        string
	status      string
	details     string
	logSections []logSection
	elapsed     float64
}

type classifiedTests struct {
	failed     []*testRecord
	passed     []*testRecord
	skipped    []*testRecord
	parentLogs []*testRecord
}

type reportCollector struct {
	out           io.Writer
	tests         map[testKey]*testRecord
	failedParents map[testKey]bool
	pkgOutput     map[string]*strings.Builder
	pkgFailed     map[string]float64
	buildOutput   map[string]*strings.Builder
	order         []*testRecord
	pkgFailOrder  []string
	buildFailed   []string
	nonJSONLines  []string
	ghActions     bool
}

func newReportCollector(out io.Writer, ghActions bool) *reportCollector {
	return &reportCollector{
		out:           out,
		ghActions:     ghActions,
		tests:         make(map[testKey]*testRecord),
		failedParents: make(map[testKey]bool),
		pkgOutput:     make(map[string]*strings.Builder),
		pkgFailed:     make(map[string]float64),
		buildOutput:   make(map[string]*strings.Builder),
	}
}

func (c *reportCollector) process(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, scannerInitBufSize), scannerMaxBufSize)

	for scanner.Scan() {
		c.handleLine(scanner.Text())
	}

	c.flushNonJSON()

	return scanner.Err()
}

func (c *reportCollector) handleLine(line string) {
	var ev testEvent
	if !strings.HasPrefix(line, "{") || json.Unmarshal([]byte(line), &ev) != nil || ev.Action == "" {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			c.nonJSONLines = append(c.nonJSONLines, line)
		}

		return
	}

	switch ev.Action {
	case actionBuildOutput:
		c.builderFor(c.buildOutput, ev.Package).WriteString(ev.Output)
	case actionBuildFail:
		c.buildFailed = append(c.buildFailed, ev.Package)
		c.emitBuildFail(ev.Package)
	case actionOutput:
		c.handleOutput(ev)
	case actionPass, actionFail, actionSkip:
		c.handleResult(ev)
	}
}

func (c *reportCollector) handleOutput(ev testEvent) {
	if ev.Test != "" {
		rec := c.getOrCreateTest(ev.Package, ev.Test)
		if !isGoTestBoilerplate(ev.Output) {
			rec.rawOutput.WriteString(ev.Output)
		}

		return
	}

	if !isPkgSummaryLine(ev.Output) {
		c.builderFor(c.pkgOutput, ev.Package).WriteString(ev.Output)
	}
}

func (c *reportCollector) handleResult(ev testEvent) {
	if ev.Test == "" {
		c.handlePackageResult(ev)

		return
	}

	rec := c.getOrCreateTest(ev.Package, ev.Test)
	rec.status = ev.Action
	rec.elapsed = ev.Elapsed
	rec.details, rec.logSections = splitContainerLogs(rec.rawOutput.String())
	c.order = append(c.order, rec)

	if ev.Action == actionFail {
		c.markFailedAncestors(ev.Package, ev.Test)
	}

	c.emitTestResult(rec)
}

func (c *reportCollector) handlePackageResult(ev testEvent) {
	pkg := shortPkg(ev.Package)

	switch ev.Action {
	case actionPass:
		fmt.Fprintf(c.out, "ok   %s (%.1fs)\n", pkg, ev.Elapsed)
	case actionSkip:
		fmt.Fprintf(c.out, "skip %s (%.1fs)\n", pkg, ev.Elapsed)
	case actionFail:
		c.pkgFailed[ev.Package] = ev.Elapsed
		c.pkgFailOrder = append(c.pkgFailOrder, ev.Package)
		fmt.Fprintf(c.out, "FAIL %s (%.1fs)\n", pkg, ev.Elapsed)

		if extra := c.packageExtraOutput(ev.Package); extra != "" {
			fmt.Fprintf(c.out, "%s\n", extra)
		}
	}
}

func (c *reportCollector) emitBuildFail(pkg string) {
	name := shortPkg(pkg)
	if c.ghActions {
		fmt.Fprintf(c.out, "::error::BUILD FAIL %s\n", name)
	} else {
		fmt.Fprintf(c.out, "BUILD FAIL %s\n", name)
	}

	if b, ok := c.buildOutput[pkg]; ok && strings.TrimSpace(b.String()) != "" {
		fmt.Fprintf(c.out, "%s\n", strings.TrimRight(b.String(), "\n"))
	}
}

func (c *reportCollector) emitTestResult(rec *testRecord) {
	label := fmt.Sprintf("%s/%s (%.1fs)", shortPkg(rec.pkg), rec.name, rec.elapsed)

	switch rec.status {
	case actionPass:
		c.emitCollapsed("PASS "+label, rec.rawOutput.String())
	case actionSkip:
		c.emitCollapsed("SKIP "+label, rec.rawOutput.String())
	case actionFail:
		c.emitFail(rec, label)
	}
}

func (c *reportCollector) emitFail(rec *testRecord, label string) {
	isParentWrapper := c.failedParents[testKey{pkg: rec.pkg, name: rec.name}]
	if !isParentWrapper {
		if c.ghActions {
			fmt.Fprintf(c.out, "::error::FAIL %s\n", label)
		} else {
			fmt.Fprintf(c.out, "FAIL %s\n", label)
		}
	}

	if rec.details != "" && (!isParentWrapper || hasErrorText(rec.details)) {
		fmt.Fprintf(c.out, "%s\n", rec.details)
	}

	for _, sec := range rec.logSections {
		c.emitLogSection(fmt.Sprintf("%s Logs (%s)", sec.title, rec.name), sec.body)
	}
}

func (c *reportCollector) emitLogSection(title, body string) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return
	}

	if c.ghActions {
		fmt.Fprintf(c.out, "::group::%s\n%s\n::endgroup::\n", title, trimmed)

		return
	}

	fmt.Fprintf(c.out, "--- %s ---\n%s\n", title, trimmed)
}

func (c *reportCollector) emitCollapsed(title, body string) {
	trimmed := strings.TrimSpace(body)
	if !c.ghActions || trimmed == "" {
		fmt.Fprintf(c.out, "%s\n", title)

		return
	}

	fmt.Fprintf(c.out, "::group::%s\n%s\n::endgroup::\n", title, trimmed)
}

func (c *reportCollector) flushNonJSON() {
	if len(c.nonJSONLines) == 0 {
		return
	}

	joined := strings.Join(c.nonJSONLines, "\n")
	if len(c.order) == 0 && len(c.buildFailed) == 0 {
		fmt.Fprintf(c.out, "%s\n", joined)

		return
	}

	c.emitCollapsed("Setup / command output", joined)
}

func (c *reportCollector) getOrCreateTest(pkg, name string) *testRecord {
	key := testKey{pkg: pkg, name: name}
	if rec, ok := c.tests[key]; ok {
		return rec
	}

	rec := &testRecord{pkg: pkg, name: name}
	c.tests[key] = rec

	return rec
}

func (c *reportCollector) builderFor(m map[string]*strings.Builder, key string) *strings.Builder {
	if b, ok := m[key]; ok {
		return b
	}

	b := &strings.Builder{}
	m[key] = b

	return b
}

func (c *reportCollector) markFailedAncestors(pkg, name string) {
	for idx := strings.LastIndex(name, "/"); idx > 0; idx = strings.LastIndex(name[:idx], "/") {
		c.failedParents[testKey{pkg: pkg, name: name[:idx]}] = true
	}
}

func (c *reportCollector) packageExtraOutput(pkg string) string {
	b, ok := c.pkgOutput[pkg]
	if !ok {
		return ""
	}

	return strings.TrimSpace(b.String())
}

func (c *reportCollector) hasSubtests(rec *testRecord) bool {
	prefix := rec.name + "/"
	for _, other := range c.order {
		if other.pkg == rec.pkg && strings.HasPrefix(other.name, prefix) {
			return true
		}
	}

	return false
}

func (c *reportCollector) classifyTests() classifiedTests {
	var res classifiedTests

	for _, rec := range c.order {
		c.classifyTest(&res, rec)
	}

	return res
}

func (c *reportCollector) classifyTest(res *classifiedTests, rec *testRecord) {
	isParent := c.hasSubtests(rec)

	if rec.status == actionFail {
		if !isParent || !c.failedParents[testKey{pkg: rec.pkg, name: rec.name}] {
			res.failed = append(res.failed, rec)
		} else if len(rec.logSections) > 0 || hasErrorText(rec.details) {
			res.parentLogs = append(res.parentLogs, rec)
		}

		return
	}

	if isParent {
		return
	}

	switch rec.status {
	case actionPass:
		res.passed = append(res.passed, rec)
	case actionSkip:
		res.skipped = append(res.skipped, rec)
	}
}

func (c *reportCollector) renderSummary(title string) string {
	classified := c.classifyTests()

	icon := "✅"
	if len(classified.failed) > 0 || len(c.buildFailed) > 0 || len(c.pkgFailOrder) > 0 {
		icon = "❌"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "### %s %s — %d failed, %d passed, %d skipped\n\n",
		icon, title, len(classified.failed), len(classified.passed), len(classified.skipped))

	c.writeBuildAndPkgFailures(&sb)
	writeFailedSection(&sb, classified.failed, classified.parentLogs)
	writeTestTable(&sb, fmt.Sprintf("✅ Passed tests (%d)", len(classified.passed)), classified.passed)
	writeTestTable(&sb, fmt.Sprintf("⏭️ Skipped tests (%d)", len(classified.skipped)), classified.skipped)

	return sb.String()
}

func (c *reportCollector) writeBuildAndPkgFailures(sb *strings.Builder) {
	for _, pkg := range c.buildFailed {
		body := ""
		if b, ok := c.buildOutput[pkg]; ok {
			body = b.String()
		}
		writeDetails(sb, detailsOpenTag,
			fmt.Sprintf("❌ Build failure: <code>%s</code>", html.EscapeString(shortPkg(pkg))),
			body, maxDetailChars)
	}

	for _, pkg := range c.pkgFailOrder {
		if extra := c.packageExtraOutput(pkg); extra != "" {
			writeDetails(sb, detailsOpenTag,
				fmt.Sprintf("❌ Package failure output: <code>%s</code>", html.EscapeString(shortPkg(pkg))),
				extra, maxDetailChars)
		}
	}

	if len(c.order) == 0 && len(c.buildFailed) == 0 && len(c.nonJSONLines) > 0 {
		writeDetails(sb, detailsOpenTag, "⚠️ Command output (no tests recorded)",
			strings.Join(c.nonJSONLines, "\n"), maxDetailChars)
	}
}

func writeFailedSection(sb *strings.Builder, failed, parentLogs []*testRecord) {
	if len(failed) > 0 {
		sb.WriteString("| Failed Test | Package | Duration |\n|---|---|---|\n")
		for _, rec := range failed {
			fmt.Fprintf(sb, "| `%s` | `%s` | %.1fs |\n", rec.name, shortPkg(rec.pkg), rec.elapsed)
		}
		sb.WriteString("\n")
	}

	for _, rec := range failed {
		if sb.Len() >= maxSummaryBytes {
			return
		}
		writeFailedRecord(sb, rec)
	}

	for _, rec := range parentLogs {
		if sb.Len() >= maxSummaryBytes {
			return
		}
		writeParentLogRecord(sb, rec)
	}
}

func writeFailedRecord(sb *strings.Builder, rec *testRecord) {
	if rec.details != "" {
		summary := fmt.Sprintf("❌ <code>%s</code> (%.1fs)", html.EscapeString(rec.name), rec.elapsed)
		writeDetails(sb, detailsOpenTag, summary, rec.details, maxDetailChars)
	}
	writeRecordLogSections(sb, rec)
}

func writeParentLogRecord(sb *strings.Builder, rec *testRecord) {
	if hasErrorText(rec.details) {
		summary := fmt.Sprintf("❌ Suite teardown/setup output (<code>%s</code>)", html.EscapeString(rec.name))
		writeDetails(sb, detailsOpenTag, summary, rec.details, maxDetailChars)
	}
	writeRecordLogSections(sb, rec)
}

func writeRecordLogSections(sb *strings.Builder, rec *testRecord) {
	for _, sec := range rec.logSections {
		if sb.Len() >= maxSummaryBytes {
			return
		}
		summary := fmt.Sprintf("📋 %s Logs (<code>%s</code>)",
			html.EscapeString(sec.title), html.EscapeString(rec.name))
		writeDetails(sb, detailsClosedTag, summary, sec.body, maxLogSectionChars)
	}
}

func writeTestTable(sb *strings.Builder, summary string, recs []*testRecord) {
	if len(recs) == 0 || sb.Len() >= maxSummaryBytes {
		return
	}

	fmt.Fprintf(sb, "<details>\n<summary>%s</summary>\n\n", summary)
	sb.WriteString("| Test | Package | Duration |\n|---|---|---|\n")
	for _, rec := range recs {
		fmt.Fprintf(sb, "| `%s` | `%s` | %.1fs |\n", rec.name, shortPkg(rec.pkg), rec.elapsed)
	}
	sb.WriteString("\n</details>\n\n")
}

func writeDetails(sb *strings.Builder, openTag, summary, content string, maxChars int) {
	cleaned := strings.TrimSpace(stripANSI(content))
	if cleaned == "" {
		return
	}

	cleaned = truncateTail(cleaned, maxChars)
	fence := codeFence(cleaned)

	fmt.Fprintf(sb, "%s\n<summary>%s</summary>\n\n%stext\n%s\n%s\n\n</details>\n\n",
		openTag, summary, fence, cleaned, fence)
}

func splitContainerLogs(raw string) (string, []logSection) {
	var details strings.Builder
	var sections []logSection
	var current *logSection
	var currentBody strings.Builder

	flush := func() {
		if current == nil {
			return
		}
		current.body = strings.TrimSpace(currentBody.String())
		if current.body != "" {
			sections = append(sections, *current)
		}
		current = nil
		currentBody.Reset()
	}

	for line := range strings.SplitSeq(raw, "\n") {
		if m := logSectionPattern.FindStringSubmatch(line); len(m) == logSectionMatchGroups {
			flush()
			current = &logSection{title: strings.TrimSpace(m[1])}

			continue
		}

		if current != nil {
			currentBody.WriteString(line)
			currentBody.WriteByte('\n')
		} else {
			details.WriteString(line)
			details.WriteByte('\n')
		}
	}

	flush()

	return strings.TrimSpace(details.String()), sections
}

func isGoTestBoilerplate(line string) bool {
	trimmed := strings.TrimSpace(line)

	return strings.HasPrefix(trimmed, "=== RUN") ||
		strings.HasPrefix(trimmed, "=== PAUSE") ||
		strings.HasPrefix(trimmed, "=== CONT") ||
		strings.HasPrefix(trimmed, "--- PASS:") ||
		strings.HasPrefix(trimmed, "--- FAIL:") ||
		strings.HasPrefix(trimmed, "--- SKIP:")
}

func isPkgSummaryLine(line string) bool {
	trimmed := strings.TrimSpace(line)

	return trimmed == "" ||
		trimmed == "PASS" ||
		trimmed == "FAIL" ||
		strings.HasPrefix(trimmed, "ok  \t") ||
		strings.HasPrefix(trimmed, "FAIL\t") ||
		strings.HasPrefix(trimmed, "?   \t")
}

func hasErrorText(s string) bool {
	return strings.Contains(s, "Error Trace:") ||
		strings.Contains(s, "Error:") ||
		strings.Contains(s, "panic:") ||
		strings.Contains(s, "FAIL")
}

func shortPkg(pkg string) string {
	if pkg == "" {
		return "unknown"
	}

	return path.Base(pkg)
}

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

func truncateTail(s string, maxChars int) string {
	if len(s) <= maxChars {
		return s
	}

	dropped := len(s) - maxChars
	tail := s[dropped:]
	if nl := strings.IndexByte(tail, '\n'); nl >= 0 && nl < len(tail)-1 {
		dropped += nl + 1
		tail = tail[nl+1:]
	}

	return fmt.Sprintf("... [truncated %d earlier bytes; see job log for full output] ...\n%s", dropped, tail)
}

func codeFence(content string) string {
	fence := "~~~~"
	for strings.Contains(content, fence) {
		fence += "~"
	}

	return fence
}

func main() {
	title := flag.String("title", "Integration Tests", "Summary heading")
	summaryPath := flag.String("summary", os.Getenv("GITHUB_STEP_SUMMARY"), "Path to append markdown summary")
	ghActions := flag.Bool("gh-actions", os.Getenv("GITHUB_ACTIONS") == "true", "Emit GitHub Actions log commands")
	flag.Parse()

	collector := newReportCollector(os.Stdout, *ghActions)
	if err := collector.process(os.Stdin); err != nil {
		fmt.Fprintf(os.Stderr, "test report error: %v\n", err)
		os.Exit(1)
	}

	if *summaryPath == "" {
		return
	}

	summary := collector.renderSummary(*title)
	file, err := os.OpenFile(*summaryPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, summaryFilePermissions)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to open summary file: %v\n", err)

		return
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "failed to close summary file: %v\n", closeErr)
		}
	}()

	if _, writeErr := file.WriteString(summary); writeErr != nil {
		fmt.Fprintf(os.Stderr, "failed to write summary: %v\n", writeErr)
	}
}
