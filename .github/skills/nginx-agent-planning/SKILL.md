---
name: nginx-agent-planning
description: 'Task planning, security boundary analysis, layer ordering, and definition of done for NGINX Agent v3. Use when starting any non-trivial task, reading issues or specs, planning multi-layer changes, or creating an implementation plan.'
---

# NGINX Agent Planning and Task Approach

## Before Writing Code

1. **Read the requirement** -- Understand the user or issue goal, target NGINX edition (OSS, Plus, Plus + NAP, or NGINXless), and deployment mode (systemd/package, container, or rootless).
2. **Write testable acceptance criteria** -- State what must succeed, what invalid inputs must be rejected, and what existing behaviour must remain unchanged.
3. **Assess trust boundaries and security impact**:
   - **Management plane file paths** (`ConfigApplyRequest`, `ContentUpdateRequest`, `ConfigUploadRequest`) -> Must be validated against `allowed_directories` and `regexInvalidPath` (`..`, `*`, whitespace, control chars).
   - **External file downloads** (`ExternalFileOperator`) -> Must enforce configured timeouts, TLS settings, and allowed directories before moving files into place.
   - **Filesystem writes** -> Must obey `gosec` caps: files `<= 0600` (`0o600`), directories `<= 0750` (`0o750`, or explicit documented exceptions).
   - **Credentials, tokens, and TLS keys** -> Must never be logged in `slog` attributes or error strings; Plus repo certs and JWTs must never be written into git-tracked paths.
   - **Command execution** -> NGINX binary invocations (`nginx -t`, `nginx -s reload`) go through `pkg/host/exec` without shell interpolation.
4. **Check public Go module compatibility**:
   - `api/grpc/mpi/v1` and `pkg/*` are imported by external consumers (including NGINX Gateway Fabric and management planes).
   - Never renumber protobuf tags, change wire types, or break exported `pkg/` signatures without an explicit breaking-change plan.
5. **Check runtime & plane matrix**:
   - **Primary (`model.Command`) vs Auxiliary (`model.Auxiliary`)**: Does the change preserve read-only isolation on `auxiliary_command`?
   - **NGINX OSS vs Plus**: Plus-only capabilities (HTTP API upstream mutations, Plus metrics, license checks) must degrade cleanly or return a clear `COMMAND_STATUS_FAILURE` on OSS.
   - **NGINXless & Rootless**: Agent can run when no NGINX binary/process is present (`test/integration/nginxless`) and as an unprivileged user (`test/docker/nginx-rootless-*`).
6. **Identify affected layers and codegen** -- Determine every package, generated artifact, and test suite touched before editing code.
7. **Produce an ordered plan** -- List files to modify in dependency order and specify how each step will be verified.

---

## Layer Impact Checklist

- [ ] Touches `.proto` files in `api/grpc/mpi/v1/`? -> Run `buf generate` (updates `*.pb.go`, `*_grpc.pb.go`, `*.pb.validate.go`, and `docs/proto/protos.md`) and regenerate `v1fakes` if service interfaces changed.
- [ ] Changes an interface with `//counterfeiter:generate`? -> Run `go generate ./...` to update `<pkg>fakes/fake_*.go`.
- [ ] Adds or edits NGINX OSS/Plus metrics in `catalog/{nginx,nginxplus}/`? -> Run `make nginx-metadata-gen` or `make nginxplus-metadata-gen` (requires Docker/Podman for `otel/weaver` + `mdatagen`).
- [ ] Edits `metadata.yaml` in `certificatereceiver` or `containermetricsreceiver`? -> Run `go generate ./internal/collector/<receiver>/...`.
- [ ] Adds a config key, flag, or feature gate? -> Wire `flags.go`, `defaults.go`, `types.go`, `config.go`, `mapper.go` (if remote-configurable), `nginx-agent.conf`, and `test/types/config.go`.
- [ ] Spawns goroutines or opens channels/streams? -> Wire cancellation into `Close(ctx)` + `sync.WaitGroup` so `goleak` and `make race-condition-test` pass.
- [ ] Modifies collector rendering (`otelcol.tmpl` or `settings.go`)? -> Verify generated YAML validity with `confmap` / collector unit tests and `make metrics-test` if applicable.

---

## Ordering Rules for Multi-Layer Changes

Implement cross-cutting changes in this sequence so every intermediate step compiles:

1. **Protobuf / Public API** -- Update `api/grpc/mpi/v1/*.proto` or `pkg/*`, then run `cd api/grpc && go run github.com/bufbuild/buf/cmd/buf@v1.30.1 generate`.
2. **Configuration** -- Add keys, defaults, struct fields, flags, and proto mappers in `internal/config/`.
3. **Domain Models & Datasources** -- Update `internal/model/` and parsers/scrapers/builders in `internal/datasource/`.
4. **Operators & Services** -- Implement business logic in `internal/file/`, `internal/nginx/`, `internal/command/`, `internal/watcher/`, or `internal/collector/`.
5. **Counterfeiter Fakes** -- Run `go generate ./...` so service/operator fakes match new interface signatures.
6. **Bus Topics & Plugins** -- Wire topics in `internal/bus/topics.go`, handlers in `Plugin.Process()` / `Subscriptions()`, and registration in `internal/plugin/plugin_manager.go`.
7. **OTel Weaver Catalog (if metrics changed)** -- Update `catalog/` and run `make nginx-metadata-gen` / `make nginxplus-metadata-gen`.
8. **Tests** -- Add numbered table-driven unit tests (`Test 1: ...`), negative/error-path tests, mock server updates (`test/mock/`), and integration tests (`test/integration/`).
9. **Pre-push Verification** -- Run `make unit-test`, `make race-condition-test`, `make lint`, `make format`, and `go mod tidy`.

---

## Definition of Done

Do not mark a task complete until every applicable row passes:

| Touched Area | Required Action | Verification |
| --- | --- | --- |
| Any `.go` file | F5 copyright header, `slog.*Context` snake_case keys, complexity `<= 12`, line length `<= 120` | `make lint` and `make format` pass cleanly |
| `api/grpc/mpi/v1/*.proto` | Regenerate stubs, validators, proto docs, and `v1fakes` | `make lint` (runs `buf generate`) + `git diff` shows updated `docs/proto/protos.md` |
| Mocked Go interface | Regenerate `counterfeiter` fakes | `go generate ./...` produces no uncommitted diff |
| `catalog/{nginx,nginxplus}/*.yaml` | Regenerate receiver `metadata.yaml` + `internal/metadata/` | `make nginx-metadata-gen` / `make nginxplus-metadata-gen` succeeds |
| Concurrency / plugins / watchers | Verify race-free shutdown and zero leaked goroutines | `make unit-test` and `make race-condition-test` both pass |
| `go.mod` / imports | Tidy module dependencies | `go mod tidy && make no-local-changes` passes |

---

## Scope Assessment

| Scope | Indicators | Approach |
| --- | --- | --- |
| Trivial | Typo, comment, single localized bug with obvious fix | Implement directly -> `make unit-test` + `make lint` |
| Small | Single package (<80 lines), no proto or config schema change | Brief plan -> implement -> unit + race tests |
| Medium | 2-4 packages, new config flag, new metric, or new watcher behavior | Explicit file-by-file plan -> implement layer by layer -> unit + race + targeted integration test |
| Large | New MPI RPC, config apply state change, new plugin, or public API change | Written design plan -> confirm compatibility -> staged implementation |

---

## Common Planning Mistakes

- Trusting `docs/architecture/config_apply.md` blindly -- several topic and plugin names there (`Resource Plugin`, `WriteConfigSuccessfulTopic`, `ConfigApplySuccessfulTopic`) were refactored in v3; check `internal/nginx/nginx_plugin.go` and `internal/watcher/watcher_plugin.go`.
- Forgetting `auxiliary_command` -- broadcasting a bus message without checking `logger.ServerType(ctx)` can cause both primary and auxiliary plugin instances to handle or duplicate responses.
- Running `make generate` without Docker/Podman -- `generate` depends on `nginx-metadata-gen` and `nginxplus-metadata-gen`, which run `otel/weaver` in a container. When Docker is unavailable and `catalog/` is untouched, run `buf generate` and `go generate ./...` directly.
- Exceeding `.golangci.yml` complexity/signature limits -- `cyclop`/`revive` fail above complexity 12, >5 parameters, or >3 return values; decompose helper functions early during design.
- Only running `make unit-test` (`CGO_ENABLED=0`) and skipping `make race-condition-test` (`CGO_ENABLED=1 -race`) when touching plugins, channels, or watchers.
