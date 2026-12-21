// Copyright (c) F5, Inc.
//
// This source code is licensed under the Apache License, Version 2.0 license found in the
// LICENSE file in the root directory of this source tree.

package nginx

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nginx/agent/v3/pkg/host/exec"
)

const (
	packageQueryTimeout        = 5 * time.Second
	packageLookupRetryInterval = time.Minute
	minimumPlusPackageMajor    = 37
	packageVersionMatchCount   = 5
	ownerPathSplitLimit        = 2
	nginxPlusPackageName       = "nginx-plus"
	dpkgStatusFile             = "/var/lib/dpkg/status"
	apkInstalledFile           = "/lib/apk/db/installed"
)

var rpmDBFiles = []string{
	"/var/lib/rpm/rpmdb.sqlite",
	"/var/lib/rpm/rpmdb.sqlite-wal",
	"/var/lib/rpm/rpmdb.sqlite-shm",
	"/var/lib/rpm/Packages",
	"/var/lib/rpm/Packages.db",
	"/usr/lib/sysimage/rpm/rpmdb.sqlite",
	"/usr/lib/sysimage/rpm/rpmdb.sqlite-wal",
	"/usr/lib/sysimage/rpm/rpmdb.sqlite-shm",
	"/usr/lib/sysimage/rpm/Packages",
	"/usr/lib/sysimage/rpm/Packages.db",
}

type packageManager string

const (
	dpkgManager packageManager = "dpkg"
	rpmManager  packageManager = "rpm"
	apkManager  packageManager = "apk"
)

type packageDBSnapshot struct {
	manager    packageManager
	signature  string
	identified bool
}

type packageVersionCacheKey struct {
	binaryPath    string
	binaryRelease string
}

type packageVersionCacheEntry struct {
	checkedAt    time.Time
	packageValue string
	snapshot     packageDBSnapshot
}

type mismatchWarningKey struct {
	binaryPath    string
	binaryRelease string
	packageValue  string
}

type packageRelease struct {
	component string
	major     int
	minor     int
	patch     int
}

var (
	binaryPlusReleasePattern = regexp.MustCompile(`nginx-plus-r([0-9]+)\.([0-9]+)\.([0-9]+)(?:\.([0-9]+))?`)
	debPackageVersionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)-([0-9]+)(?:[~+.-][0-9A-Za-z.+~:-]*)?$`)

	// RPM and APK formats follow the nginx.org packaging conventions, e.g. 37.3.0-1.el9.ngx and 37.3.0-r1.
	rpmPackageVersionPattern = regexp.MustCompile(
		`^([0-9]+)\.([0-9]+)\.([0-9]+)-([0-9]+)(?:\.[0-9A-Za-z][0-9A-Za-z.+_~-]*)?$`)
	apkPackageVersionPattern = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)-r([0-9]+)$`)
)

// PackageVersionResolver upgrades the release portion of a Plus binary version when
// the installed nginx-plus package can be identified and its release matches.
type PackageVersionResolver struct {
	executer exec.ExecInterface

	entries  map[packageVersionCacheKey]packageVersionCacheEntry
	warnings map[mismatchWarningKey]struct{}
	now      func() time.Time
	snapshot func() packageDBSnapshot
	mu       sync.Mutex
}

// NewPackageVersionResolver creates a resolver using the supplied command executor.
func NewPackageVersionResolver(executer exec.ExecInterface) *PackageVersionResolver {
	return &PackageVersionResolver{
		executer: executer,
		entries:  make(map[packageVersionCacheKey]packageVersionCacheEntry),
		warnings: make(map[mismatchWarningKey]struct{}),
		now:      time.Now,
		snapshot: func() packageDBSnapshot { return installedPackageDBSnapshot(executer) },
	}
}

// FullVersion returns the binary version unless a recognized installed nginx-plus
// package version confirms a matching release prefix.
func (r *PackageVersionResolver) FullVersion(ctx context.Context, binaryPath, binaryVersion string) string {
	binaryRelease, indexes, ok := parseBinaryPlusRelease(binaryVersion)
	if !ok || binaryRelease.major < minimumPlusPackageMajor {
		return binaryVersion
	}

	packageValue, manager := r.installedPackageVersion(ctx, binaryPath, binaryRelease)
	if packageValue == "" {
		return binaryVersion
	}

	installedRelease, ok := parsePackageVersion(manager, packageValue)
	if !ok {
		return binaryVersion
	}

	if installedRelease.major != binaryRelease.major ||
		installedRelease.minor != binaryRelease.minor ||
		installedRelease.patch != binaryRelease.patch {
		r.warnMismatch(ctx, binaryPath, binaryVersion, binaryRelease, packageValue)

		return binaryVersion
	}

	release := fmt.Sprintf("nginx-plus-r%d.%d.%d.%s",
		binaryRelease.major, binaryRelease.minor, binaryRelease.patch, installedRelease.component)

	return binaryVersion[:indexes[0]] + release + binaryVersion[indexes[1]:]
}

func (r *PackageVersionResolver) installedPackageVersion(
	ctx context.Context,
	binaryPath string,
	binaryRelease packageRelease,
) (string, packageManager) {
	if r.executer == nil {
		return "", ""
	}

	resolvedPath, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		return "", ""
	}

	snapshot := r.snapshot()
	key := packageVersionCacheKey{
		binaryPath:    binaryPath,
		binaryRelease: formatBinaryRelease(binaryRelease),
	}
	now := r.now()

	r.mu.Lock()
	defer r.mu.Unlock()

	// Successful lookups are reused until the package database changes. Misses may be
	// caused by transient query failures, so they are retried after a short interval.
	if entry, ok := r.entries[key]; ok &&
		entry.snapshot == snapshot &&
		((snapshot.identified && entry.packageValue != "") ||
			now.Sub(entry.checkedAt) < packageLookupRetryInterval) {
		return entry.packageValue, snapshot.manager
	}

	packageValue := r.queryInstalledPackageVersion(ctx, snapshot.manager, resolvedPath)

	r.entries[key] = packageVersionCacheEntry{
		snapshot:     snapshot,
		packageValue: packageValue,
		checkedAt:    now,
	}

	return packageValue, snapshot.manager
}

func (r *PackageVersionResolver) queryInstalledPackageVersion(
	ctx context.Context,
	manager packageManager,
	binaryPath string,
) string {
	switch manager {
	case dpkgManager:
		return r.queryDpkgPackageVersion(ctx, binaryPath)

	case rpmManager:
		return r.queryRPMPackageVersion(ctx, binaryPath)

	case apkManager:
		return r.queryAPKPackageVersion(ctx, binaryPath)
	default:
		return ""
	}
}

func (r *PackageVersionResolver) queryDpkgPackageVersion(ctx context.Context, binaryPath string) string {
	ownerOutput, err := r.run(ctx, "dpkg-query", "-S", binaryPath)
	if err != nil || !dpkgOwnsNginxPlus(ownerOutput.String(), binaryPath) {
		return ""
	}

	versionOutput, err := r.run(ctx, "dpkg-query", "-W", "-f=${Version}", nginxPlusPackageName)
	if err != nil {
		return ""
	}

	return strings.TrimSpace(versionOutput.String())
}

func (r *PackageVersionResolver) queryRPMPackageVersion(ctx context.Context, binaryPath string) string {
	const rpmQueryFormat = "%{NAME} %{VERSION}-%{RELEASE}\n"
	ownerOutput, err := r.run(ctx, "rpm", "-qf", "--qf", rpmQueryFormat, binaryPath)
	if err != nil {
		return ""
	}

	return rpmOwnerVersion(ownerOutput.String())
}

func (r *PackageVersionResolver) queryAPKPackageVersion(ctx context.Context, binaryPath string) string {
	ownerOutput, err := r.run(ctx, "apk", "info", "--who-owns", binaryPath)
	if err != nil {
		return ""
	}

	packageName, version, ok := parseAPKOwnerVersion(ownerOutput.String(), binaryPath)
	if !ok || packageName != nginxPlusPackageName {
		return ""
	}

	return version
}

func (r *PackageVersionResolver) run(ctx context.Context, command string, args ...string) (*bytes.Buffer, error) {
	commandCtx, cancel := context.WithTimeout(ctx, packageQueryTimeout)
	defer cancel()

	output, err := r.executer.RunCmd(commandCtx, command, args...)
	if output == nil {
		output = bytes.NewBuffer(nil)
	}

	return output, err
}

func (r *PackageVersionResolver) warnMismatch(
	ctx context.Context,
	binaryPath string,
	binaryVersion string,
	binaryRelease packageRelease,
	packageValue string,
) {
	key := mismatchWarningKey{
		binaryPath:    binaryPath,
		binaryRelease: formatBinaryRelease(binaryRelease),
		packageValue:  packageValue,
	}

	r.mu.Lock()
	if _, warned := r.warnings[key]; warned {
		r.mu.Unlock()

		return
	}
	r.warnings[key] = struct{}{}
	r.mu.Unlock()

	slog.WarnContext(ctx, "NGINX Plus binary and package versions do not match",
		"binary_path", binaryPath,
		"binary_version", binaryVersion,
		"package_version", packageValue)
}

func parseBinaryPlusRelease(version string) (packageRelease, []int, bool) {
	indexes := binaryPlusReleasePattern.FindStringSubmatchIndex(version)
	if indexes == nil {
		return packageRelease{}, nil, false
	}
	if end := indexes[1]; end < len(version) &&
		(version[end] == '.' || (version[end] >= '0' && version[end] <= '9')) {
		return packageRelease{}, nil, false
	}

	major, err := strconv.Atoi(version[indexes[2]:indexes[3]])
	if err != nil {
		return packageRelease{}, nil, false
	}
	minor, err := strconv.Atoi(version[indexes[4]:indexes[5]])
	if err != nil {
		return packageRelease{}, nil, false
	}
	patch, err := strconv.Atoi(version[indexes[6]:indexes[7]])
	if err != nil {
		return packageRelease{}, nil, false
	}

	component := ""
	if indexes[8] >= 0 {
		component = version[indexes[8]:indexes[9]]
	}

	return packageRelease{major: major, minor: minor, patch: patch, component: component}, indexes[:2], true
}

func parsePackageVersion(manager packageManager, version string) (packageRelease, bool) {
	version = strings.TrimSpace(version)
	var matches []string
	switch manager {
	case dpkgManager:
		matches = debPackageVersionPattern.FindStringSubmatch(version)
	case rpmManager:
		matches = rpmPackageVersionPattern.FindStringSubmatch(version)
	case apkManager:
		matches = apkPackageVersionPattern.FindStringSubmatch(version)
	default:
		return packageRelease{}, false
	}

	if len(matches) != packageVersionMatchCount {
		return packageRelease{}, false
	}

	major, err := strconv.Atoi(matches[1])
	if err != nil {
		return packageRelease{}, false
	}
	minor, err := strconv.Atoi(matches[2])
	if err != nil {
		return packageRelease{}, false
	}
	patch, err := strconv.Atoi(matches[3])
	if err != nil {
		return packageRelease{}, false
	}

	return packageRelease{
		major:     major,
		minor:     minor,
		patch:     patch,
		component: matches[4],
	}, true
}

func dpkgOwnsNginxPlus(output, binaryPath string) bool {
	for _, line := range strings.Split(output, "\n") {
		ownerAndPath := strings.SplitN(strings.TrimSpace(line), ": ", ownerPathSplitLimit)
		if len(ownerAndPath) != 2 || strings.TrimSpace(ownerAndPath[1]) != binaryPath {
			continue
		}
		owner := strings.TrimSpace(ownerAndPath[0])
		if architecture := strings.IndexByte(owner, ':'); architecture >= 0 {
			owner = owner[:architecture]
		}

		if owner == nginxPlusPackageName {
			return true
		}
	}

	return false
}

func rpmOwnerVersion(output string) string {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != nginxPlusPackageName {
			continue
		}

		return fields[1]
	}

	return ""
}

func parseAPKOwnerVersion(output, binaryPath string) (packageName, version string, ok bool) {
	for _, line := range strings.Split(output, "\n") {
		pathAndOwner := strings.SplitN(strings.TrimSpace(line), " is owned by ", ownerPathSplitLimit)
		if len(pathAndOwner) != 2 || strings.TrimSpace(pathAndOwner[0]) != binaryPath {
			continue
		}

		owner := strings.TrimSpace(pathAndOwner[1])
		const packagePrefix = nginxPlusPackageName + "-"
		if !strings.HasPrefix(owner, packagePrefix) {
			return "", "", false
		}

		packageVersion := strings.TrimPrefix(owner, packagePrefix)
		if !apkPackageVersionPattern.MatchString(packageVersion) {
			return "", "", false
		}

		return nginxPlusPackageName, packageVersion, true
	}

	return "", "", false
}

func formatBinaryRelease(release packageRelease) string {
	formatted := fmt.Sprintf("r%d.%d.%d", release.major, release.minor, release.patch)
	if release.component != "" {
		formatted += "." + release.component
	}

	return formatted
}

func installedPackageDBSnapshot(executer exec.ExecInterface) packageDBSnapshot {
	if snapshot := packageDBSnapshotForFiles(dpkgManager, dpkgStatusFile); snapshot.identified {
		return snapshot
	}
	if snapshot := packageDBSnapshotForFiles(apkManager, apkInstalledFile); snapshot.identified {
		return snapshot
	}
	if snapshot := packageDBSnapshotForFiles(rpmManager, rpmDBFiles...); snapshot.identified {
		return snapshot
	}

	// If the database is in an unfamiliar location, still allow a best-effort query
	// using an installed package-manager client. The negative result is throttled.
	if executer != nil {
		for _, candidate := range []struct {
			manager packageManager
			command string
		}{
			{manager: dpkgManager, command: "dpkg-query"},
			{manager: rpmManager, command: "rpm"},
			{manager: apkManager, command: "apk"},
		} {
			if _, err := executer.FindExecutable(candidate.command); err == nil {
				return packageDBSnapshot{manager: candidate.manager}
			}
		}
	}

	return packageDBSnapshot{}
}

func packageDBSnapshotForFiles(manager packageManager, paths ...string) packageDBSnapshot {
	signatures := make([]string, 0, len(paths))
	for _, path := range paths {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			signatures = append(signatures, statSignature(path, info))
		}
	}
	sort.Strings(signatures)
	if len(signatures) == 0 {
		return packageDBSnapshot{}
	}

	return packageDBSnapshot{
		manager:    manager,
		signature:  strings.Join(signatures, "|"),
		identified: true,
	}
}

func statSignature(path string, info os.FileInfo) string {
	return fmt.Sprintf("%s:%d:%d:%d", path, info.ModTime().UnixNano(), info.Size(), info.Mode())
}
