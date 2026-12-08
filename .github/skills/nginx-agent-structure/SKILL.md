---
name: nginx-agent-structure
description: 'NGINX Agent v3 architecture, MessagePipe topic routing, Command vs Auxiliary planes, Config Apply/rollback flow, gRPC/watcher internals, and codegen map. Use when exploring the codebase, tracing message flow, or debugging apply, watcher, or gRPC issues.'
---

# NGINX Agent Architecture & Flow

## Layer Boundaries

- **Public (`api/grpc/mpi/v1`, `pkg/*`)**: Zero `internal/` imports. Preserve protobuf wire compatibility and `pkg/` signatures.
- **Wiring (`internal/plugin/plugin_manager.go`)**: Only package that imports all plugins (`LoadPlugins()`).
- **Plugins (`internal/{command,nginx,watcher,collector}`)**: Implement `bus.Plugin`; talk to sibling plugins **only** via `MessagePipe.Process()`, never direct references.
- **Services/Operators (`internal/file`, `internal/nginx/*_operator.go`, `internal/datasource/*`)**: Called synchronously by owning plugin (`NginxPlugin` owns `FileManagerService` + `NginxService`); never publish to `MessagePipe`.

## MessagePipe (`internal/bus/`)

- **Intercepted reconfigure topics** (handled in `MessagePipe.Run()`, **never** broadcast on `p.bus` -- calls `Plugin.Reconfigure()` sequentially and rolls back all plugins on error):
  - `AgentConfigUpdateTopic` (`CommandPlugin` -> emits `DataPlaneResponseTopic`)
  - `ConnectionAgentConfigUpdateTopic` (`CommandPlugin` on `CreateConnectionResponse` -> no response)
- **Unused legacy constants** in `topics.go`: `UpdatedInstancesTopic`, `WriteConfigSuccessfulTopic`, `CredentialUpdatedTopic` have no runtime publishers/subscribers (`docs/architecture/config_apply.md` also references a removed `Resource Plugin`).

| Active Topic | Publisher | Subscriber(s) | Payload |
| --- | --- | --- | --- |
| `ResourceUpdateTopic` | `Watcher` | `CommandPlugin`*, `NginxPlugin`, `Collector` | `*mpi.Resource` |
| `InstanceHealthTopic` | `Watcher` | `CommandPlugin`* | `[]*mpi.InstanceHealth` |
| `NginxConfigUpdateTopic` | `Watcher` | `NginxPlugin`*, `Collector` | `*model.NginxConfigContext` |
| `ConnectionCreatedTopic` | `CommandPlugin` | `NginxPlugin`* | `*mpi.CreateConnectionResponse` |
| `ConnectionResetTopic` | `Watcher` (cred rotation) | `CommandPlugin`*, `NginxPlugin`* | `grpc.GrpcConnectionInterface` |
| `ConfigUploadRequestTopic` | `CommandPlugin` | `NginxPlugin`* | `*mpi.ManagementPlaneRequest` |
| `ConfigApplyRequestTopic` | `CommandPlugin` (primary) | `Watcher`, `NginxPlugin` (primary) | `*mpi.ManagementPlaneRequest` |
| `ContentUpdateRequestTopic` | `CommandPlugin` (primary) | `NginxPlugin` (primary) | `*mpi.ManagementPlaneRequest` |
| `EnableWatchersTopic` | `NginxPlugin` | `Watcher` | `*model.EnableWatchers` |
| `DataPlaneHealthRequestTopic` | `CommandPlugin` | `Watcher` | nil |
| `DataPlaneHealthResponseTopic` | `Watcher` | `CommandPlugin`* | `[]*mpi.InstanceHealth` |
| `APIActionRequestTopic` | `CommandPlugin` (primary) | `NginxPlugin` | `*mpi.ManagementPlaneRequest` |
| `DataPlaneResponseTopic` | `NginxPlugin`, `CommandPlugin`, `MessagePipe` | `CommandPlugin`* | `*mpi.DataPlaneResponse` |

*\*Filtered by `logger.ServerType(ctx) == plugin.serverType.String()` (`model.Command` vs `model.Auxiliary`). Missing `logger.ServerTypeContextKey` on `ctx` drops or misroutes messages.*

## Dual Planes, gRPC, & Config Apply

- **Primary (`command` + `nginx`) vs Auxiliary (`auxiliary-command` + `auxiliary-nginx`)**: Share one `manifestLock` (`*sync.RWMutex`) for `/var/lib/nginx-agent/manifest.json`. Auxiliary is strictly read-only (never subscribes to `ConfigApplyRequestTopic` or `ContentUpdateRequestTopic`).
- **gRPC & Proxy (`internal/grpc/`)**: `CredentialWatcherService` rotates certs/tokens by creating a new `GrpcConnection` and emitting `ConnectionResetTopic`. `proxy_dialer.go` handles HTTP CONNECT proxies (`proxy.tls` and `proxy_auth_method` are separate from target gRPC TLS).
- **Live Config Apply & Rollback (`internal/nginx/nginx_plugin.go`, `internal/file/file_manager_service.go`)**:
  1. `ConfigApplyRequestTopic` -> `Watcher` adds `instanceID` to `instancesWithConfigApplyInProgress`, pauses file/instance watchers, and queues mid-apply contexts in `pendingNginxConfigContexts`.
  2. `FileManagerService.ConfigApply()` (under `manifestLock`): checks `allowed_directories` + `ValidateFilePath()` -> diffs against `manifest.json` -> fetches via `GetFile` / chunked `GetFileStream` (`> max_file_size`) / `ExternalFileOperator` (`ID-1310`) + `ValidateFileHash()` -> writes backups & files -> returns `WriteStatus`:
     - `NoChange` / `Error` (pre-write) -> `completeConfigApply()` (`EnableWatchersTopic` + `DataPlaneResponse`).
     - `RollbackRequired` (mid-write failure) -> `DataPlaneResponse(ERROR)` -> `Rollback()` -> `completeConfigApply(FAILURE)`.
     - `OK` -> `NginxPlugin.applyConfig()`: reparses config -> `nginx -t` (`treat_errors_as_warnings`) -> `nginx -s reload` while `nginx_log_tailer_operator.go` tails `error.log` for `nginx_reload_monitoring_period` (10s) and checks worker PIDs -> on error, `Rollback()` + reload previous config; always finishes with `completeConfigApply()` so `Watcher` flushes `pendingNginxConfigContexts` and re-enables watchers.

## Generated Artifacts

| Generated Output | Source | Command |
| --- | --- | --- |
| `api/grpc/mpi/v1/*.pb*.go`, `docs/proto/protos.md` | `api/grpc/mpi/v1/*.proto` | `cd api/grpc && go run github.com/bufbuild/buf/cmd/buf@v1.30.1 generate` |
| `**/v1fakes/*`, `**/*fakes/fake_*.go` | `//counterfeiter:generate` | `go generate ./...` |
| `internal/collector/{nginx,nginxplus}receiver/metadata.yaml` + `internal/metadata/**` | `catalog/{nginx,nginxplus}/*.yaml` | `make nginx-metadata-gen` / `make nginxplus-metadata-gen` (needs Docker/Podman) |
| `internal/collector/{certificate,containermetrics}receiver/**/internal/metadata/**` | Receiver `metadata.yaml` | `go generate ./internal/collector/...` |
