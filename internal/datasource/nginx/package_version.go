// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package nginx

import (
	"context"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nginx/agent/v3/pkg/host/exec"
)

const (
	nginxPlusPackageName       = "nginx-plus"
	minimumPlusPackageMajor    = 37
	packageQueryTimeout        = 5 * time.Second
	packageLookupRetryInterval = time.Minute
	maxPackageVersionCacheSize = 64
)

var (
	binaryPlusReleasePattern = regexp.MustCompile(`nginx-plus-r([0-9]+)\.([0-9]+)\.([0-9]+)(?:\.[0-9]+)?`)

	// Matches deb (37.3.0-1~noble), rpm (37.3.0-1.el9.ngx) and apk (37.3.0-r1) package versions.
	packageVersionPattern = regexp.MustCompile(
		`^([0-9]+)\.([0-9]+)\.([0-9]+)-r?([0-9]+)(?:[~+.][0-9A-Za-z.+~_-]*)?$`)

	packageQueries = []packageQuery{
		{
			command: "dpkg-query",
			args:    []string{"-W", "-f=${db:Status-Status} ${Version}", nginxPlusPackageName},
			parse:   parseDpkgVersion,
		},
		{
			command: "rpm",
			args:    []string{"-q", "--qf", "%{VERSION}-%{RELEASE}", nginxPlusPackageName},
			parse:   strings.TrimSpace,
		},
		{
			command: "apk",
			args:    []string{"list", "--installed", nginxPlusPackageName},
			parse:   parseAPKVersion,
		},
	}
)

type packageQuery struct {
	parse   func(output string) string
	command string
	args    []string
}

type packageVersionCacheKey struct {
	binaryVersion string
	pid           int32
}

type packageVersionCacheEntry struct {
	checkedAt time.Time
	version   string
	resolved  bool
}

// PackageVersionResolver adds the package component of the installed nginx-plus package
// to the NGINX Plus release reported by nginx -v, e.g. nginx-plus-r37.3.0 -> nginx-plus-r37.3.0.1.
type PackageVersionResolver struct {
	executer exec.ExecInterface
	cache    map[packageVersionCacheKey]packageVersionCacheEntry
	now      func() time.Time
	mu       sync.Mutex
}

func NewPackageVersionResolver(executer exec.ExecInterface) *PackageVersionResolver {
	return &PackageVersionResolver{
		executer: executer,
		cache:    make(map[packageVersionCacheKey]packageVersionCacheEntry),
		now:      time.Now,
	}
}

// FullVersion returns binaryVersion with the full package release if the installed nginx-plus
// package matches the release reported by nginx -v. Otherwise binaryVersion is returned unchanged.
// Results are cached per NGINX process; failed lookups are retried after packageLookupRetryInterval.
func (r *PackageVersionResolver) FullVersion(ctx context.Context, pid int32, binaryVersion string) string {
	binaryRelease := binaryPlusReleasePattern.FindStringSubmatchIndex(binaryVersion)
	if binaryRelease == nil {
		return binaryVersion
	}
	major, err := strconv.Atoi(binaryVersion[binaryRelease[2]:binaryRelease[3]])
	if err != nil || major < minimumPlusPackageMajor {
		return binaryVersion
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	key := packageVersionCacheKey{pid: pid, binaryVersion: binaryVersion}
	now := r.now()
	if entry, ok := r.cache[key]; ok && (entry.resolved || now.Sub(entry.checkedAt) < packageLookupRetryInterval) {
		return entry.version
	}

	version, resolved := r.resolve(ctx, binaryVersion, binaryRelease)

	if len(r.cache) >= maxPackageVersionCacheSize {
		clear(r.cache)
	}
	r.cache[key] = packageVersionCacheEntry{version: version, resolved: resolved, checkedAt: now}

	return version
}

// resolve returns the version to report and whether the package lookup succeeded.
func (r *PackageVersionResolver) resolve(ctx context.Context, binaryVersion string, binaryRelease []int) (
	string, bool,
) {
	packageVersion := r.installedPackageVersion(ctx)
	matches := packageVersionPattern.FindStringSubmatch(packageVersion)
	if matches == nil {
		return binaryVersion, false
	}

	release := binaryVersion[binaryRelease[2]:binaryRelease[7]]
	if packageRelease := strings.Join(matches[1:4], "."); packageRelease != release {
		slog.WarnContext(ctx, "NGINX Plus binary and package versions do not match",
			"binary_version", binaryVersion, "package_version", packageVersion)

		return binaryVersion, true
	}

	return binaryVersion[:binaryRelease[0]] + "nginx-plus-r" + release + "." + matches[4] +
		binaryVersion[binaryRelease[1]:], true
}

func (r *PackageVersionResolver) installedPackageVersion(ctx context.Context) string {
	for _, query := range packageQueries {
		if _, err := r.executer.FindExecutable(query.command); err != nil {
			continue
		}

		queryCtx, cancel := context.WithTimeout(ctx, packageQueryTimeout)
		output, err := r.executer.RunCmd(queryCtx, query.command, query.args...)
		cancel()
		if err != nil || output == nil {
			return ""
		}

		return query.parse(output.String())
	}

	return ""
}

// parseDpkgVersion parses "installed 37.3.0-1~noble", ignoring packages that are removed
// but still have configuration files on disk.
func parseDpkgVersion(output string) string {
	status, version, ok := strings.Cut(strings.TrimSpace(output), " ")
	if !ok || status != "installed" {
		return ""
	}

	return version
}

// parseAPKVersion parses "nginx-plus-37.3.0-r1 x86_64 {nginx-plus} (...) [installed]".
func parseAPKVersion(output string) string {
	fields := strings.Fields(output)
	if len(fields) == 0 {
		return ""
	}

	return strings.TrimPrefix(fields[0], nginxPlusPackageName+"-")
}
