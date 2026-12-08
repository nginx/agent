---
name: nginx-agent-packaging-ci
description: 'PGO builds, nfpm deb/rpm/apk packaging, SELinux, test/docker container images, and GitHub Actions CI workflows for NGINX Agent v3. Use when modifying Makefile*, nfpm configs, scripts/, Dockerfiles, or .github/workflows/.'
---

# NGINX Agent Packaging, Containers, and CI

## Build & `nfpm` Packaging

- **PGO**: `default.pgo` is committed at repo root (`make build` uses `-pgo=default.pgo`; release `make package` uses `GOWORK=off CGO_ENABLED=0 GOOS=linux -pgo=auto`). Refresh via `make generate-pgo-profile`.
- **Keep both `nfpm` configs in sync** when adding files, dirs, or scripts:
  - `.nfpm.yaml` -- release packages (`make package` in `Makefile.packaging`).
  - `scripts/packages/.local-nfpm.yaml` -- unsigned snapshot packages (`make local-{deb,rpm,apk}-package`) used by CI and `make integration-test`.
- **Distro-specific hooks**: `apk` wires `preupgrade`/`postupgrade` in addition to `preinstall`/`postinstall`/`preremove`/`postremove` (`scripts/packages/`). `rpm` ships `scripts/selinux/nginx_agent.{te,fc,if,pp}` -- update SELinux rules if the agent accesses new host paths, sockets, or ports.

## Test Containers (`test/docker/`, `Makefile.containers`)

- No root production Dockerfile exists; `test/docker/{nginx-oss,nginx-plus,nginx-plus-and-nap,nginx-rootless-oss,nginx-rootless-plus,nginx-official-image,load}` and `test/mock/` power tests.
- `Makefile.containers` auto-selects `docker` or `podman` and maps `OS_RELEASE` -> `CONTAINER_OS_TYPE` (`deb`/`rpm`/`apk`).
- **Secrets**: Never `COPY`/`ADD` `nginx-repo.{crt,key}` or `license.jwt` into image layers -- pass certs via `--secret id=nginx-crt`/`nginx-key` (`build/certs/`) and JWT via runtime `NGINX_LICENSE_JWT`.
- Pin tool container versions (`otel/weaver`, `semconvgen`, `opa`) in `dependencies.Dockerfile` (parsed by `Makefile.weaver` and tracked by Renovate).

## GitHub Actions (`.github/workflows/`)

- Pin every `uses:` action to a **40-char commit SHA** with a version comment (`@<sha> # vX.Y.Z`).
- Keep top-level `permissions: contents: read`; elevate (`id-token: write`, `contents: write`) per job only.
- **Fork & bot PR gate**: Every step/job accessing Azure Key Vault OIDC (`nginx/ci-self-hosted/.github/actions/get-from-vault`) or private NGINX Plus registries must guard with:
  ```yaml
  if: ${{ !github.event.pull_request.head.repo.fork && !startsWith(github.head_ref, 'dependabot-') && !startsWith(github.head_ref, 'renovate/') }}
  ```
