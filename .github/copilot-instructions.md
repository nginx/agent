# Agent Instructions

F5 NGINX Agent v3 (`github.com/nginx/agent/v3`) -- companion daemon that discovers and monitors NGINX OSS and NGINX Plus instances, applies and rolls back configurations remotely, executes NGINX Plus HTTP API actions, and collects NGINX/host/container metrics and security logs via an embedded OpenTelemetry Collector. Communicates over the bidirectional gRPC Management Plane Interface (`api/grpc/mpi/v1`) with a primary (`command`, read/write) and optional (`auxiliary_command`, read-only) management plane.

## References

| Topic | Link |
| --- | --- |
| NGINX Agent v3 docs | <https://docs.nginx.com/nginx-one-console/agent/> |
| NGINX directives & variables | <https://nginx.org/en/docs/> |
| NGINX Plus HTTP API | <https://nginx.org/en/docs/http/ngx_http_api_module.html> |
| OpenTelemetry Collector | <https://opentelemetry.io/docs/collector/> |
| OpenTelemetry Weaver | <https://github.com/open-telemetry/weaver> |
| Buf / Protobuf | <https://buf.build/docs/> |

## Public Module Surface

| Package | Role | External Consumers |
| --- | --- | --- |
| `api/grpc/mpi/v1` | Protobuf messages, `CommandService` & `FileService` gRPC stubs, validators | NGINX Gateway Fabric (`nginx/nginx-gateway-fabric`), NGINX One Console, mock/custom management planes |
| `pkg/*` (`config`, `files`, `host`, `id`, `nginxprocess`, `tls`) | Exported Go helper libraries (feature constants, file hashing/chunking, process inspection, UUIDs, self-signed TLS) | External Go modules importing `github.com/nginx/agent/v3/pkg/...` |

Treat breaking wire or Go signature changes in `api/grpc/mpi/v1` and `pkg/` as public API changes. Everything under `internal/` is private to this repository.

Use the codebase as the authoritative reference for patterns and style (`docs/architecture/config_apply.md` predates v3 refactors -- check `internal/` directly). Plan before implementing. Read files before modifying them.

---

## Build, Test, Validate

| Command | Purpose |
| --- | --- |
| `make build` | Build `build/nginx-agent` with PGO (`-pgo=default.pgo`) |
| `make unit-test` | Run unit tests (`CGO_ENABLED=0`, `./internal/... ./api/... ./cmd/... ./pkg/...`) and generate `build/test/coverage.out` |
| `make race-condition-test` | Run unit tests with `-race` (`CGO_ENABLED=1`, `./internal/... ./api/... ./cmd/...`) |
| `make lint` | Run `go vet`, `golangci-lint` (`.golangci.yml`), and `buf generate` in `api/grpc` |
| `make format` | Format Go code via `gofumpt -l -w -extra .` |
| `make generate` | Run `nginx-metadata-gen` + `nginxplus-metadata-gen` (Docker/Podman `otel/weaver`), `buf generate`, and `go generate ./...` |
| `make integration-test` | Build local package + mock gRPC server and run `testcontainers-go` integration suites |
| `make metrics-test` | Build local package + mock OTel collector and run metrics integration suite |
| `make performance-test` | Run Go benchmarks (`-count 10 -bench=.`) to `build/test/benchmark.txt` |

Pre-push gate (`lefthook.yml`) runs in strict sequence: `make generate` -> `make lint` -> `make format` -> `go mod tidy` -> `make no-local-changes`. Always commit regenerated files so `git diff --quiet` passes.

---

## Project Layout

| Path | Purpose |
| --- | --- |
| `cmd/agent/` | `nginx-agent` binary entry point (`main.go`) and `goleak` `TestMain` |
| `api/grpc/mpi/v1/` | Protobuf definitions (`command.proto`, `common.proto`, `files.proto`), generated stubs/validators, `v1fakes/` |
| `pkg/` | Public reusable Go packages (`config`, `files`, `host`, `id`, `nginxprocess`, `tls`) |
| `internal/bus/` | `MessagePipe` pub/sub event bus, `Plugin` interface, topic constants (`topics.go`) |
| `internal/plugin/` | Plugin wiring (`LoadPlugins`: primary/auxiliary `command` + `nginx`, `collector`, `watcher`) |
| `internal/command/` | `CommandPlugin` & `CommandService`: gRPC connection lifecycle, `Subscribe` loop, status/health reporting |
| `internal/nginx/` | `NginxPlugin`, `NginxService`, instance/process/log-tailer operators, NGINX Plus API actions |
| `internal/file/` | `FileManagerService`, `FileOperator`, `ExternalFileOperator`: config apply, chunked transfer, `manifest.json`, rollback |
| `internal/watcher/` | `Watcher` plugin + sub-watchers (`instance`, `file`, `health`, `process`, `credentials`) |
| `internal/collector/` | Embedded OpenTelemetry Collector plugin, `otelcol.tmpl`, custom receivers & security-violation processors |
| `internal/config/` | Cobra/Viper flags, `NGINX_AGENT_*` env binding, defaults, validation, proto mappers |
| `internal/datasource/` | NGINX config parser (`crossplane`), SSL cert inspection, NGINX stub_status/Plus scrapers, proto builders |
| `internal/grpc/` | gRPC dialer, mTLS/token credentials, HTTP CONNECT proxy dialer |
| `catalog/` & `templates/` | OpenTelemetry Weaver metric catalogs (`nginx`, `nginxplus`) and `mdatagen` templates |
| `test/` | `integration/` (`testcontainers-go`), `mock/` (gRPC & OTel servers), `docker/`, `helpers/`, `protos/`, `types/`, `load/` |
| `scripts/` | `nfpm` packaging scripts, systemd/openrc units, SELinux policy (`scripts/selinux/`) |

---

## Skills

| Skill | SDLC Stage | When to load |
| --- | --- | --- |
| `nginx-agent-planning` | Plan | Starting any non-trivial task, designing multi-layer changes, writing implementation plans |
| `nginx-agent-structure` | Plan + Dev | Exploring the codebase, tracing `MessagePipe` topics, understanding Config Apply or dual-plane routing |
| `nginx-agent-add-feature` | Dev | Adding config flags/env vars, MPI protobuf RPCs/messages, bus topics/plugins, or NGINX Plus API actions |
| `nginx-agent-otel-metrics` | Dev | Modifying metric catalogs (`catalog/`), OTel receivers/processors, or `otelcol.tmpl` |
| `nginx-agent-testing` | Test | Writing unit, race, `counterfeiter` fake, `goleak`, `testcontainers` integration, or benchmark tests |
| `nginx-agent-debugging` | Bugfix | Diagnosing config apply rollbacks, watcher races, gRPC mTLS/proxy issues, OTel failures, or leaks/races |
| `nginx-agent-packaging-ci` | Build + CI | Working on PGO builds, `nfpm` deb/rpm/apk packages, SELinux, `test/docker/` images, or GitHub Actions |
| `nginx-agent-code-review` | Review | Reviewing PRs or local branches (chat, `/pr-review` prompt, or automated review) |

---

## Key Invariants

- **File path & permission security**: Every management-plane file read/write/delete must pass `allowed_directories` checks (`FileManagerService`) and path validation (`regexInvalidPath` in `internal/config/config.go` blocks `..`, `*`, whitespace, and control chars). Keep file permissions `<= 0600` and directory permissions `<= 0750` (`gosec` G301/G302/G306).
- **Codegen -- never hand-edit**: Never manually edit `*.pb.go`, `*_grpc.pb.go`, `*.pb.validate.go`, `docs/proto/protos.md` (`buf generate`), `*fakes/fake_*.go` (`counterfeiter`), `internal/collector/{nginx,nginxplus}receiver/metadata.yaml` (`make *-metadata-gen`), or `internal/collector/**/internal/metadata/**` (`mdatagen`).
- **Dual management plane isolation**: `model.Command` (read/write) and `model.Auxiliary` (read-only observer) share a single `manifestLock` (`*sync.RWMutex`) and tag contexts with `logger.ServerTypeContextKey`. Auxiliary plugins must never subscribe to `ConfigApplyRequestTopic` / `ContentUpdateRequestTopic` or mutate NGINX state.
- **Config apply safety**: Always suppress file/instance watchers during config apply (`ConfigApplyRequestTopic` -> `EnableWatchersTopic`), validate via `nginx -t`, monitor NGINX error logs across reload, and restore backups via `FileManagerService.Rollback()` on failure.
- **Strict `.golangci.yml` compliance**:
  - Prepend the F5 Apache 2.0 copyright header (`goheader`) to every new `.go` file.
  - Enforce 120-char max line length (`lll`), max cyclomatic/cognitive complexity 12 (`cyclop`/`revive`), max 5 parameters, and max 3 return values.
  - Use context-aware logging (`slog.InfoContext(ctx, ...)` / `slog.ErrorContext(ctx, ...)`) with `snake_case` attribute keys (`sloglint`).
  - Access protobuf fields via generated getters (`msg.GetField()`, never `msg.Field`, enforced by `protogetter`).
  - Alias `go.opentelemetry.io/otel/sdk/metric` as `metricSdk` (`importas`).
  - Do not leave `TODO`, `BUG`, `FIXME`, or `HACK` comments (`godox`), and always name + explain suppressions (`//nolint:<linter> // reason`, `nolintlint`).
- **Table-driven tests & goroutine lifecycle**: Prefix table test case names with `Test 1:`, `Test 2:`, etc. (`CONTRIBUTING.md`). Ensure every background goroutine spawned in `Init` or `Subscribe` terminates cleanly in `Close(ctx)` (`goleak.VerifyTestMain`).
- **Credentials**: Never commit or log certs, private keys, auth tokens, or `NGINX_LICENSE_JWT`. Mount Plus repo certs in Docker builds with `--secret` (`build/certs/nginx-repo.{crt,key}`), and fetch CI secrets via Azure Key Vault OIDC (`az-sync`).

---

## Code Review

For any PR or branch review, load and follow [`nginx-agent-code-review`](/.github/skills/nginx-agent-code-review/SKILL.md). It owns the review workflow, verification gates, severity ladder, detached-worktree safety, and output format, and delegates codebase specifics to the domain skills above.

Minimum reviewer discipline:

- Comment only at >80% confidence after reading the surrounding code and callers.
- Be concise, actionable, and file+line specific.
- Verify NGINX directive/API behaviour against <https://nginx.org/en/docs/> and NGINX Agent v3 behaviour against <https://docs.nginx.com/nginx-one-console/agent/> before flagging or approving; cite the page used.
- Never include secrets, tokens, certificates, or license JWTs in review output.
