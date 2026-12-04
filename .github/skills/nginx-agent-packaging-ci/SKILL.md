---
name: nginx-agent-packaging-ci
description: 'PGO binary builds, nfpm system packaging (deb, rpm, apk), SELinux policy, test container Dockerfiles, lefthook pre-push checks, and GitHub Actions CI workflows for NGINX Agent v3. Use when modifying Makefiles, packaging configs, Dockerfiles, or CI pipelines.'
---

# NGINX Agent Build, Packaging, Containers, and CI

## Binary Build & Profile-Guided Optimization (PGO)

- **Main binary** (`Makefile`):
  - `make build` compiles `cmd/agent/main.go` into `build/nginx-agent` using `-pgo=default.pgo` and `-ldflags="-s -w -X main.version=... -X main.commit=... -X main.date=..."`.
  - Release packages (`Makefile.packaging` -> `make package`) cross-compile static Linux binaries (`GOWORK=off CGO_ENABLED=0 GOOS=linux GOARCH={amd64,arm64}`) with `-pgo=auto`.
- **Updating `default.pgo`**:
  - `default.pgo` at the repo root is checked into git. Refresh it via `make generate-pgo-profile` (combines CPU profiles from container integration tests and `internal/watcher/instance` benchmarks via `go tool pprof -proto`).

---

## System Packaging (`nfpm` & Lifecycle Scripts)

Two `nfpm` configurations exist -- keep shared contents/scripts aligned when adding packaged files or directories:

| Config File | Used By | Purpose |
| --- | --- | --- |
| `.nfpm.yaml` | `make package` (`Makefile.packaging`) | Release multi-distro matrix (`deb`, `rpm`, `apk` across Ubuntu, Debian, RHEL/EL 8-10, Amazon Linux 2/2023, SLES 15-16, Alpine 3.20-3.24) |
| `scripts/packages/.local-nfpm.yaml` | `make local-{deb,rpm,apk}-package` (`Makefile`) | Unsigned snapshot packages (`build/nginx-agent-<ver>-SNAPSHOT-<commit>.{deb,rpm,apk}`) consumed by `ci.yml` and local `make integration-test` |

### Packaged Assets & Lifecycle Hooks

- `/usr/bin/nginx-agent` -- agent binary
- `/etc/nginx-agent/nginx-agent.conf` -- `config|noreplace` (`0640`)
- `/etc/systemd/system/nginx-agent.service` (systemd) and `/etc/init.d/nginx-agent` (OpenRC, `apk` only)
- `/etc/logrotate.d/nginx-agent` (`0644`)
- `/var/log/nginx-agent` and `/var/lib/nginx-agent` -- runtime directories
- Lifecycle scripts (`scripts/packages/`): `preinstall.sh`, `postinstall.sh`, `preremove.sh`, `postremove.sh`, and `upgrade-agent-config.sh` (`apk` also wires `preupgrade`/`postupgrade`).
- **SELinux (`rpm` only)**: `scripts/selinux/nginx_agent.{te,fc,if,pp}` and `nginx_agent_selinux.8`. If the agent needs access to a new host path, socket, or port on RHEL/Rocky/Alma/Oracle Linux, update the SELinux policy module alongside `allowed_directories`.

---

## Test Container Images (`test/docker/` & `Makefile.containers`)

`nginx-agent` does not ship a standalone production Dockerfile at the repo root; container files under `test/docker/` and `test/mock/` power integration, metrics, rootless, and load testing:

| Directory | Purpose | Secret / Auth Requirement |
| --- | --- | --- |
| `test/docker/nginx-oss/{deb,rpm,apk}/` | NGINX OSS + local/repo agent package | Public `packages.nginx.org` |
| `test/docker/nginx-plus/{deb,rpm,apk}/` | NGINX Plus + agent package | `--secret id=nginx-crt,src=build/certs/nginx-repo.crt` & `nginx-key` |
| `test/docker/nginx-plus-and-nap/deb/` | NGINX Plus + App Protect WAF + agent | Same `--secret` repo cert/key mounts |
| `test/docker/nginx-rootless-oss/deb/` | Non-root NGINX OSS + agent | Public |
| `test/docker/nginx-rootless-plus/deb/` | Non-root NGINX Plus + agent | `--secret` repo cert/key mounts |
| `test/docker/nginx-official-image/{deb,apk}/` | Layers local agent package onto official NGINX OSS/Plus images | Plus requires private registry login + `NGINX_LICENSE_JWT` |
| `test/docker/load/` | Load testing container (`make load-test-image`) | `--secret` repo cert/key mounts |

### Container Rules

- `Makefile.containers` auto-detects `docker` vs `podman` (`CONTAINER_CLITOOL`) and maps `OS_RELEASE` -> `CONTAINER_OS_TYPE` (`deb`, `rpm`, `apk`).
- **Never** `COPY` or `ADD` `nginx-repo.crt`, `nginx-repo.key`, or `license.jwt` into a Dockerfile layer -- always pass certs via BuildKit `--secret` mounts and Plus JWT via runtime env (`NGINX_LICENSE_JWT`).
- Pin helper tool container digests/versions in `dependencies.Dockerfile` (`otel/weaver`, `semconvgen`, `opa`) so Renovate/Dependabot updates them automatically.

---

## Pre-Push Gate & CI Workflows (`.github/workflows/`)

### Local Pre-Push Hook (`lefthook.yml`)

Installed via `make install-tools`. Runs sequentially and aborts on first failure:

1. `make generate` (`nginx-metadata-gen`, `nginxplus-metadata-gen`, `buf generate`, `go generate ./...`)
2. `make lint` (`go vet`, `golangci-lint` v2, `buf generate`)
3. `make format` (`gofumpt -l -w -extra .`)
4. `go mod tidy`
5. `make no-local-changes` (`git diff --quiet`)

### Primary CI Pipeline (`.github/workflows/ci.yml`)

- **Triggers**: `pull_request` (`opened`, `reopened`, `synchronize`) and `push` to `main` / `release-*` (`paths-ignore` skips `**.md`, `docs/**`, `hugo/**` on branch pushes).
- **Job graph**:
  - Independent fast jobs: `lint` (`golangci-lint-action`), `vulnerability-scan` (`vulncheck.yml`), `unit-test` (uploads `build/test/coverage.out` to Codecov), `race-condition-test`, `build-unsigned-snapshot` (`make clean local-deb-package local-rpm-package local-apk-package`).
  - Jobs depending on `build-unsigned-snapshot`:
    - `integration-tests` (Ubuntu 24.04, RHEL 9, Alpine 3.24)
    - `upgrade-tests` (Ubuntu 24.04, RHEL 9, Alpine 3.23)
    - `official-oss-image-integration-tests` & `oss-metrics-tests` (Debian bookworm + Alpine, stable & mainline)
    - `official-plus-image-integration-tests` & `plus-metrics-tests` (Alpine & Debian bookworm against Plus r34/r35)
    - `performance-tests` (`make performance-test` + `github-action-benchmark` with `220%` alert threshold)

### CI Security & Workflow Invariants

- **Pin GitHub Actions to full 40-char commit SHAs** with a trailing version comment (`uses: actions/checkout@<sha> # v7.0.1`), never mutable tags.
- **Fork & bot PR gating**: Any step or job invoking `./.github/actions/az-sync` (Azure Key Vault OIDC) or private NGINX Plus registries **must** be gated with:
  ```yaml
  if: ${{ !github.event.pull_request.head.repo.fork && !startsWith(github.head_ref, 'dependabot-') && !startsWith(github.head_ref, 'renovate/') }}
  ```
- **Least-privilege `permissions`**: Keep workflow top-level `permissions: contents: read`; grant `id-token: write` (or `contents: write`) per job only when required.
- **Release assets** (`upload-release-assets.yml`): Verifies published packages via `scripts/packages/package-check.sh` using OIDC-synced certs before uploading to GitHub Releases or Azure Blob Storage, and cleans up any temporary cert files.
