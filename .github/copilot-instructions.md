# Agent Instructions

F5 NGINX Agent v3 (`github.com/nginx/agent/v3`) -- companion daemon for remote NGINX OSS/Plus config apply and rollback, instance/file/health/credential watching, NGINX Plus HTTP API actions, and metrics/WAF log collection via an embedded OpenTelemetry Collector. Connects over bidirectional gRPC (`api/grpc/mpi/v1`) to a primary (`command`, read/write) and optional (`auxiliary_command`, read-only) management plane.

- **Docs**: [NGINX Agent v3](https://docs.nginx.com/nginx-one-console/agent/) | [NGINX directives](https://nginx.org/en/docs/) | [NGINX Plus HTTP API](https://nginx.org/en/docs/http/ngx_http_api_module.html)
- **Public Go API**: `api/grpc/mpi/v1` and `pkg/*` (`config`, `files`, `host`, `id`, `nginxprocess`, `tls`) are imported externally (NGINX Gateway Fabric, NGINX One Console). Never break wire compatibility or exported `pkg/` signatures uncoordinated. `internal/` is private.
- **Source of truth**: Trust live code over `docs/architecture/config_apply.md` (which has legacy v3 topic/plugin names). Plan before coding; check impact across OSS vs Plus, `Command` vs `Auxiliary`, NGINXless, and rootless modes.

## Build, Test, Validate

| Command | Purpose |
| --- | --- |
| `make build` | Build `build/nginx-agent` (`-pgo=default.pgo`) |
| `make unit-test` | Unit tests (`CGO_ENABLED=0`, `./internal/... ./api/... ./cmd/... ./pkg/...`) -> `build/test/coverage.out` |
| `make race-condition-test` | Race detector (`CGO_ENABLED=1 -race`, `./internal/... ./api/... ./cmd/...`; run `-race ./pkg/...` separately if touching `pkg/`) |
| `make lint` | `go vet`, `golangci-lint` (`.golangci.yml`), and `buf generate` in `api/grpc` |
| `make format` | `gofumpt -l -w -extra .` |
| `make generate` | `nginx-metadata-gen` + `nginxplus-metadata-gen` (Docker/Podman `otel/weaver`), `buf generate`, `go generate ./...` |
| `make integration-test` | Build local package + mock gRPC server and run `testcontainers-go` suites (`make metrics-test` for OTel metrics) |

Pre-push gate (`lefthook.yml`): `make generate` -> `make lint` -> `make format` -> `go mod tidy` -> `make no-local-changes`.

## Project Layout

| Path | Owns |
| --- | --- |
| `cmd/agent/` | Entry point (`main.go`) and `goleak` `TestMain` |
| `api/grpc/mpi/v1/` | `.proto` schemas, generated stubs/validators, `v1fakes/` |
| `pkg/` | Exported libraries (`config`, `files`, `host`, `id`, `nginxprocess`, `tls`) |
| `internal/bus/`, `internal/plugin/` | `MessagePipe` pub/sub bus, `Plugin` interface, `LoadPlugins()` wiring |
| `internal/command/`, `internal/grpc/` | MPI gRPC client, `Subscribe` stream, mTLS/token creds, HTTP CONNECT proxy dialer |
| `internal/nginx/`, `internal/file/` | Config apply/upload, `allowed_directories`, `manifest.json`, `nginx -t` + reload log tailing, rollback, Plus API |
| `internal/watcher/` | Instance, file, health, process, and credential watchers |
| `internal/collector/`, `catalog/` | Embedded OTel Collector, `otelcol.tmpl`, receivers/processors, Weaver metric catalogs |
| `internal/config/`, `internal/datasource/` | Cobra/Viper `NGINX_AGENT_*` config, proto mappers, `crossplane` NGINX parser, scrapers |
| `test/`, `scripts/` | `integration/`, `mock/`, `docker/`, `helpers/`, `protos/`, `nfpm` & SELinux scripts |

## Skills

| Skill | Load when |
| --- | --- |
| `nginx-agent-structure` | Tracing `MessagePipe` topics, `Command` vs `Auxiliary` planes, Config Apply/rollback, or gRPC/watcher bugs |
| `nginx-agent-add-feature` | Adding config/env keys, MPI `.proto` RPCs/messages, bus topics/plugins, or NGINX Plus API actions |
| `nginx-agent-otel-metrics` | Changing `catalog/` metrics, OTel receivers/processors, `otelcol.tmpl`, or debugging missing metrics |
| `nginx-agent-testing` | Writing/running unit, `-race`, `counterfeiter` fake, `goleak`, `testcontainers`, or local mock-server tests |
| `nginx-agent-packaging-ci` | Modifying `Makefile*`, `default.pgo`, `nfpm`, SELinux, `test/docker/`, or `.github/workflows/` |
| `nginx-agent-code-review` | Reviewing a PR or branch diff |

Keep `.github/copilot-instructions.md` and `.github/skills/*/SKILL.md` in sync in the same PR whenever your change alters documented commands, paths, topics, config/codegen wiring, packaging/CI, or invariants.

## Key Invariants

- **Filesystem security**: Every management-plane file path must pass `allowed_directories` (`FileManagerService.checkAllowedDirectory()` -> `Config.IsDirectoryAllowed()`; `resolveAllowedDirectories()` blocks `..`, `*`, whitespace, and control chars via `regexInvalidPath`). Keep file perms `<= 0600` and dir perms `<= 0750` (`gosec` G301/G302/G306).
- **Never hand-edit generated files**: `*.pb.go`, `*_grpc.pb.go`, `*.pb.validate.go`, `docs/proto/protos.md` (`buf generate`); `*fakes/fake_*.go` (`counterfeiter`); `internal/collector/{nginx,nginxplus}receiver/metadata.yaml` (`make *-metadata-gen`); `internal/collector/**/internal/metadata/**` (`mdatagen`).
- **Dual-plane isolation**: `model.Command` (read/write) and `model.Auxiliary` (read-only) share `manifestLock` (`*sync.RWMutex`) and route bus events via `logger.ServerTypeContextKey`. Auxiliary plugins must never subscribe to `ConfigApplyRequestTopic`/`ContentUpdateRequestTopic` or mutate state.
- **Config apply atomicity**: Every exit path of `ConfigApply` must re-enable watchers (`completeConfigApply()` -> `EnableWatchersTopic`); failures after disk mutation must run `FileManagerService.Rollback()`.
- **`.golangci.yml` traps**: F5 Apache 2.0 `goheader` on every `.go` file; `<= 120` chars/line (`lll`); complexity `<= 12`, `<= 5` params, `<= 3` returns (`cyclop`/`revive`); `slog.*Context(ctx, ...)` with `snake_case` keys (`sloglint`); proto getters `msg.GetField()` (`protogetter`); `metricSdk` alias for `go.opentelemetry.io/otel/sdk/metric` (`importas`); no `TODO`/`BUG`/`FIXME`/`HACK` (`godox`); named + explained `//nolint:<linter> // reason`.
- **Tests & lifecycle**: Number table test cases `Test 1:`, `Test 2:` (`CONTRIBUTING.md`). Cancel and `WaitGroup`-join all background goroutines in `Close(ctx)` (`goleak.VerifyTestMain`).
- **Secrets**: Never commit or log certs, keys, tokens, or `NGINX_LICENSE_JWT`. Use `--secret` mounts for Plus repo certs in Docker builds and OIDC Key Vault actions (`get-from-vault`) in CI.

## Code Review

Load the `nginx-agent-code-review` skill (`.github/skills/nginx-agent-code-review/SKILL.md`). Comment only at >80% confidence with verified file+line citations, check NGINX/Agent docs before flagging behaviour, and never quote credentials.
