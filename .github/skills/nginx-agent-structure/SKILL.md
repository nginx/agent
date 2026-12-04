---
name: nginx-agent-structure
description: 'NGINX Agent v3 architecture, MessagePipe pub/sub bus, primary vs auxiliary management planes, live Config Apply and rollback pipeline, and generated artifacts. Use when exploring the codebase, tracing message flow, or understanding subsystem boundaries.'
---

# NGINX Agent Architecture and Structure

## Repository Layout

```text
cmd/agent/
  main.go                       Entry point: signal context, logger init, internal.NewApp().Run()
  package_test.go               TestMain with goleak.VerifyTestMain
api/grpc/
  buf.yaml, buf.gen.yaml        Buf codegen config (go, grpc, validate-go, pseudomuto-doc)
  mpi/v1/                       Management Plane Interface v1 (.proto, *.pb.go, *.pb.validate.go, v1fakes/)
pkg/                            Public Go libraries (imported by external repos such as NGF)
  config/features.go            Feature flag string constants (certificates, configuration, metrics, ...)
  files/                        File hashing, permissions, chunked stream helpers
  host/                         Host/OS info and command execution (exec/)
  id/                           UUID and correlation/message ID generation
  nginxprocess/                 NGINX master/worker process discovery via ps/proc
  tls/                          Self-signed TLS certificate generation
internal/
  app.go                        Bootstraps Cobra/Viper config, MessagePipe, and LoadPlugins()
  bus/
    message_pipe.go             Async pub/sub dispatcher + plugin lifecycle + live Reconfigure()
    topics.go                   Topic name constants
    busfakes/                   Fake MessagePipe for plugin unit tests
  plugin/
    plugin_manager.go           LoadPlugins(): instantiates enabled plugins & shared manifestLock
  command/
    command_plugin.go           gRPC <-> bus bridge (one instance per configured management plane)
    command_service.go          CreateConnection, Subscribe recv loop, UpdateDataPlaneStatus/Health
  nginx/
    nginx_plugin.go             Orchestrates config apply/upload, content update, Plus API actions
    nginx_service.go            Instance registry, nginx -t validation, reload, upstream API calls
    nginx_instance_operator.go  Instance-level validate + reload + log-monitor coordination
    nginx_instance_process_operator.go  Worker PID tracking across reloads
    nginx_log_tailer_operator.go        Tails NGINX error.log during reload to catch runtime errors
    nginx_plus_actions.go       NGINX Plus HTTP API handlers (HTTP/stream upstreams)
  file/
    file_manager_service.go     ConfigApply, ContentUpdate, ConfigUpload, Rollback, manifest.json
    file_operator.go            Atomic/chunked disk writes, permissions, directory creation
    file_service_operator.go    gRPC FileService client operations (GetOverview, GetFile, GetFileStream)
    external_file_operator.go   HTTP/HTTPS downloads for external_data_source files (ETag/Last-Modified)
  watcher/
    watcher_plugin.go           Coordinates all background watchers; pauses during config apply
    instance/                   Discovers NGINX processes & parses nginx.conf via crossplane
    file/                       fsnotify/polling watcher on NGINX config & cert directories
    health/                     Periodic NGINX instance health checks
    credentials/                Watches auth token & TLS cert files for live rotation
    process/                    Low-level NGINX process state polling
  collector/
    otel_collector_plugin.go    Manages embedded go.opentelemetry.io/collector/otelcol instance
    factories.go                Registers receivers, processors, exporters, extensions
    settings.go, otelcol.tmpl   Renders opentelemetry-collector-agent.yaml from agent config
    nginxreceiver/              OSS stub_status + access.log receiver (Weaver + mdatagen)
    nginxplusreceiver/          NGINX Plus API receiver (Weaver + mdatagen)
    certificatereceiver/        TLS certificate expiry metric receiver (mdatagen)
    containermetricsreceiver/   cgroups v1/v2 CPU & memory scraper receiver (mdatagen)
    securityviolationsfilterprocessor/  NAP WAF syslog/gRPC security violation processor
  config/                       Cobra commands, Viper flags/env (NGINX_AGENT_*), validation, proto mappers
  datasource/                   config/ (crossplane parser), cert/, file/, nginx/, proto/
  grpc/                         gRPC connection setup, mTLS credentials, HTTP CONNECT proxy_dialer.go
  logger/                       slog setup + context helpers (correlation_id, server_type)
  model/                        Internal domain structs (NginxConfigContext, FileCache, ManifestFile, ServerType)
catalog/
  nginx/, nginxplus/            OpenTelemetry Weaver metric & attribute registries
templates/registry/metadata/    Jinja templates consumed by Weaver to emit metadata.yaml
docs/proto/protos.md            Auto-generated protobuf reference (from buf generate)
test/
  integration/                  testcontainers-go suites (managementplane, metrics, upgrade, nginxless, ...)
  mock/grpc/, mock/collector/   Standalone mock management plane gRPC & OTel collector servers
  docker/                       Test Dockerfiles (OSS, Plus, Plus+NAP, rootless, official images, load)
  helpers/, protos/, types/     Shared test builders, cert generators, goleak options
```

---

## Architectural Boundaries

| Layer | Packages | Boundary Rule |
| --- | --- | --- |
| Public API | `api/grpc/mpi/v1`, `pkg/*` | Zero imports from `internal/`. Maintain wire & Go source compatibility. |
| Bus & Plugin Wiring | `internal/bus`, `internal/plugin` | `plugin_manager.go` is the only package that imports all plugin packages together. |
| Bus Plugins | `internal/command`, `internal/nginx`, `internal/watcher`, `internal/collector` | Implement `bus.Plugin`. Communicate with other plugins exclusively via `MessagePipe.Process()`, never by holding direct references to sibling plugins. |
| Domain Services & Operators | `internal/file`, `internal/nginx/*_operator.go`, `internal/datasource/*` | Owned and called synchronously by plugins (`NginxPlugin` owns `FileManagerService` and `NginxService`). Must not publish directly to `MessagePipe`. |

---

## MessagePipe & Active Topic Routing

`MessagePipe` (`internal/bus/message_pipe.go`) runs a buffered channel loop (`defaultMessagePipeChannelSize = 100`) backed by `vardius/message-bus`.

### Special Intercepted Topics (Not Broadcast on `p.bus`)

`MessagePipe.Run()` intercepts two topics before `p.bus.Publish` and invokes `Plugin.Reconfigure(ctx, agentConfig)` sequentially on every registered plugin (rolling back all plugins if any returns an error):

| Topic | Publisher | Handled By | Payload |
| --- | --- | --- | --- |
| `AgentConfigUpdateTopic` | `CommandPlugin` (`UpdateAgentConfigRequest`) | `MessagePipe.Reconfigure()` (emits `DataPlaneResponseTopic`) | `*mpi.ManagementPlaneRequest` |
| `ConnectionAgentConfigUpdateTopic` | `CommandPlugin` (`CreateConnectionResponse`) | `MessagePipe.Reconfigure()` (no response emitted) | `*mpi.AgentConfig` |

### Standard Pub/Sub Topics (`internal/bus/topics.go`)

| Topic | Publisher(s) | Subscriber(s) | Payload |
| --- | --- | --- | --- |
| `ResourceUpdateTopic` | `Watcher` (instance discovery) | `CommandPlugin`*, `NginxPlugin`, `Collector` | `*mpi.Resource` |
| `InstanceHealthTopic` | `Watcher` (health watcher) | `CommandPlugin`* | `[]*mpi.InstanceHealth` |
| `NginxConfigUpdateTopic` | `Watcher` (config parse / flush) | `NginxPlugin`*, `Collector` | `*model.NginxConfigContext` |
| `ConnectionCreatedTopic` | `CommandPlugin` | `NginxPlugin`* | `*mpi.CreateConnectionResponse` |
| `ConnectionResetTopic` | `Watcher` (credential rotation) | `CommandPlugin`*, `NginxPlugin`* | `grpc.GrpcConnectionInterface` |
| `ConfigUploadRequestTopic` | `CommandPlugin` (`Subscribe`) | `NginxPlugin`* | `*mpi.ManagementPlaneRequest` |
| `ConfigApplyRequestTopic` | `CommandPlugin` (`Subscribe`, primary only) | `Watcher`, `NginxPlugin` (primary only) | `*mpi.ManagementPlaneRequest` |
| `ContentUpdateRequestTopic` | `CommandPlugin` (`Subscribe`, primary only) | `NginxPlugin` (primary only) | `*mpi.ManagementPlaneRequest` |
| `EnableWatchersTopic` | `NginxPlugin` (`completeConfigApply`) | `Watcher` | `*model.EnableWatchers` |
| `DataPlaneHealthRequestTopic` | `CommandPlugin` (`Subscribe`) | `Watcher` | nil / trigger |
| `DataPlaneHealthResponseTopic` | `Watcher` | `CommandPlugin`* | `[]*mpi.InstanceHealth` |
| `APIActionRequestTopic` | `CommandPlugin` (`Subscribe`, primary only) | `NginxPlugin` | `*mpi.ManagementPlaneRequest` |
| `DataPlaneResponseTopic` | `NginxPlugin`, `CommandPlugin`, `MessagePipe` | `CommandPlugin`* | `*mpi.DataPlaneResponse` |

*\*Filtered by `logger.ServerType(ctx) == plugin.serverType.String()` when both `command` and `auxiliary_command` are active ( note: `Watcher` publishes `ResourceUpdateTopic` and `InstanceHealthTopic` for each configured plane).*

**Legacy unused topic constants**: `UpdatedInstancesTopic`, `WriteConfigSuccessfulTopic`, and `CredentialUpdatedTopic` remain in `internal/bus/topics.go` from earlier iterations and have no active runtime publishers/subscribers. Likewise, `docs/architecture/config_apply.md` references a removed `Resource Plugin` -- always follow the live flow below.

---

## Primary vs Auxiliary Management Plane

Configured in `internal/plugin/plugin_manager.go`:

- **Primary (`model.Command`)**: Registers `command` (`CommandPlugin`) + `nginx` (`NginxPlugin`). Full read/write capabilities (config apply, content update, config upload, Plus API actions).
- **Auxiliary (`model.Auxiliary`)**: Registers `auxiliary-command` (`CommandPlugin`) + `auxiliary-nginx` (`NginxPlugin`). Read-only observer: reports inventory, health, and config uploads, but **never** subscribes to `ConfigApplyRequestTopic` or `ContentUpdateRequestTopic`.
- **Concurrency & Routing**:
  - Both `NginxPlugin` instances share one `manifestLock` (`*sync.RWMutex`) passed from `LoadPlugins` so concurrent manifest reads (`ConfigUpload`) and writes (`ConfigApply`) never race.
  - Contexts carry `logger.ServerTypeContextKey` (`model.Command` or `model.Auxiliary`) so `DataPlaneResponseTopic` and connection events only reach the originating plane's `CommandPlugin` and `NginxPlugin`.

---

## Live Config Apply & Rollback Pipeline

```text
Management Plane (gRPC Subscribe stream)
  -> CommandPlugin receives ManagementPlaneRequest_ConfigApplyRequest
      - Checks FeatureConfiguration enabled & serverType == model.Command
      - Publishes ConfigApplyRequestTopic
  -> Watcher.handleConfigApplyRequest() [runs concurrently on bus]
      - Appends instanceID to instancesWithConfigApplyInProgress
      - Disables fileWatcherService & instanceWatcherService (queues any mid-apply contexts in pendingNginxConfigContexts)
  -> NginxPlugin.handleConfigApplyRequest()
      - Calls FileManagerService.ConfigApply(ctx, req) [under manifestLock]:
          1. Validates every target path against allowed_directories
          2. Diffs overview hashes vs disk & manifest.json -> DetermineFileActions()
          3. Fetches missing/changed files via FileService (GetFile / chunked GetFileStream) or ExternalFileOperator (HTTP/HTTPS)
          4. Backs up originals in memory/temp, writes/deletes files on disk, updates manifest.json
          5. Returns model.WriteStatus: NoChange | Error | RollbackRequired | OK
      - Branch on WriteStatus:
          * NoChange -> completeConfigApply() -> EnableWatchersTopic + DataPlaneResponse(OK)
          * Error (pre-write failure, e.g. disallowed dir) -> completeConfigApply() -> EnableWatchersTopic + DataPlaneResponse(FAILURE)
          * RollbackRequired (mid-write failure) -> DataPlaneResponse(ERROR, "rolling back") -> FileManagerService.Rollback() -> completeConfigApply(FAILURE)
          * OK (files written) -> NginxPlugin.applyConfig():
              1. Reparses written NGINX config (crossplane)
              2. NginxService.ApplyConfig() -> InstanceOperator.Validate() (`nginx -t`)
              3. InstanceOperator.Reload() (`nginx -s reload`) while LogTailerOperator tails error.log for `nginx_reload_monitoring_period` (default 10s) and ProcessOperator verifies new worker PIDs
              4. If validate/reload/log-tail fails:
                 - Emits DataPlaneResponse(ERROR)
                 - Calls FileManagerService.Rollback(ctx, instanceID) + re-validates/reloads previous config
                 - Calls completeConfigApply() -> EnableWatchersTopic + DataPlaneResponse(FAILURE, rollback status)
              5. If reload succeeds:
                 - Updates FileManagerService config context
                 - Calls completeConfigApply(newConfigContext) -> EnableWatchersTopic + DataPlaneResponse(OK)
  -> Watcher.handleEnableWatchers()
      - Removes instanceID from instancesWithConfigApplyInProgress
      - Flushes any queued pendingNginxConfigContexts & re-enables file/instance watchers
```

---

## Generated Artifacts -- Never Hand-Edit

| Generated Path | Source of Truth | Generator Command | Needs Docker? |
| --- | --- | --- | --- |
| `api/grpc/mpi/v1/*.pb.go`, `*_grpc.pb.go`, `*.pb.validate.go` | `api/grpc/mpi/v1/*.proto` | `cd api/grpc && go run github.com/bufbuild/buf/cmd/buf@v1.30.1 generate` (or `make lint` / `make generate`) | No |
| `docs/proto/protos.md` | `api/grpc/mpi/v1/*.proto` | Same `buf generate` command above (`pseudomuto-doc` plugin) | No |
| `**/v1fakes/*`, `**/*fakes/fake_*.go` | `//counterfeiter:generate` annotations | `go generate ./...` (or `go generate ./path/to/pkg/...`) | No |
| `internal/collector/{nginx,nginxplus}receiver/metadata.yaml` | `catalog/{nginx,nginxplus}/*.yaml` + `templates/registry/metadata/` | `make nginx-metadata-gen` / `make nginxplus-metadata-gen` | **Yes** (`otel/weaver`) |
| `internal/collector/*receiver/internal/metadata/**`, `generated_package_test.go` | Receiver `metadata.yaml` (`//go:generate mdatagen metadata.yaml`) | `go generate ./internal/collector/...` (also run at end of `*-metadata-gen`) | No (requires `mdatagen` in `PATH` if invoked standalone) |
