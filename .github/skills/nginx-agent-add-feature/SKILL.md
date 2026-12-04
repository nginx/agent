---
name: nginx-agent-add-feature
description: 'Step-by-step checklists for adding configuration options, feature flags, MPI gRPC protobuf RPCs/messages, MessagePipe topics/plugins, and NGINX Plus API actions in NGINX Agent v3.'
---

# Adding Features to NGINX Agent

## 1. Adding a Configuration Option or Feature Flag

Configuration is managed via Cobra + Viper (`internal/config/`) with `KeyDelimiter = "_"` and environment prefix `NGINX_AGENT`.

### Checklist

1. **Feature gate (if introducing a toggleable feature)**:
   - Add the constant in `pkg/config/features.go` (public package) and include it in `DefaultFeatures()` in `internal/config/defaults.go` if enabled by default.
2. **Key constant**:
   - Define the hierarchical Viper key in `internal/config/flags.go` using `pre(ParentKey) + "my_option"`.
   - Because `KeyDelimiter` is `_`, Viper automatically binds `NGINX_AGENT_<UPPERCASE_KEY>` and validates env vars against `viperInstance.AllKeys()` in `checkDeprecatedEnvVars()`.
3. **Default value**:
   - Add `DefMyOption` in `internal/config/defaults.go`.
4. **Struct definition**:
   - Add the field to the corresponding struct in `internal/config/types.go` with aligned struct tags (`json`, `yaml`, `mapstructure` -- enforced by `tagalign` in `.golangci.yml`).
5. **Flag registration & resolution**:
   - Register the Cobra/pflag and Viper default in `registerFlags()` in `internal/config/config.go`.
   - Read and validate it in `ResolveConfig()` (or its sub-resolvers such as `client()`, `collector()`, `command()`, `watchers()`).
6. **Remote config proto mapping (if management-plane configurable)**:
   - Update `FromAgentRemoteConfigProto()` / `ToAgentConfigProto()` in `internal/config/mapper.go` (and `api/grpc/mpi/v1/` if new proto fields are needed).
7. **Sample config & test fixtures**:
   - Document commented defaults in `nginx-agent.conf` if user-facing.
   - Update `test/types/config.go` (`AgentConfig()`) if unit tests require the new default populated.
   - Add numbered table-driven tests in `internal/config/config_test.go` and `mapper_test.go` covering YAML file, CLI flag, `NGINX_AGENT_*` env override, and invalid input rejection.

### Gotchas

- `checkDeprecatedEnvVars()` logs a warning for any `NGINX_AGENT_*` env var not registered in Viper before `Execute()` -- always register defaults/flags in `registerFlags()`.
- File/directory path options must be validated with `ValidateFilePath()` (`regexInvalidPath` blocks `..`, `*`, whitespace, and control chars).
- Keep `tagalign` order: `json`, `yaml`, `yml`, `toml`, `mapstructure`, `binding`, `validate`.

---

## 2. Adding or Extending an MPI gRPC Message / RPC

`api/grpc/mpi/v1` is a **public contract** shared with NGINX One Console and NGINX Gateway Fabric.

### Checklist

1. **Edit `.proto` schema**:
   - Update `command.proto`, `common.proto`, or `files.proto` under `api/grpc/mpi/v1/`.
   - Add `buf/validate/validate.proto` constraints (`[(buf.validate.field)...]`) on untrusted fields.
   - Never reuse or renumber existing field tags; reserve removed tags (`reserved 14;`).
2. **Regenerate protobuf code & docs**:
   ```bash
   cd api/grpc && go run github.com/bufbuild/buf/cmd/buf@v1.30.1 generate
   ```
   Confirm `*.pb.go`, `*_grpc.pb.go`, `*.pb.validate.go`, and `docs/proto/protos.md` are updated.
3. **Regenerate gRPC client/stream fakes (if service RPCs changed)**:
   ```bash
   go generate ./api/grpc/mpi/v1/...
   ```
4. **Update proto helpers & test builders**:
   - Update conversion helpers in `internal/datasource/proto/` and test fixture builders in `test/protos/`.
   - Always read proto fields with getter methods (`req.GetMyField()`), never direct struct field access (`protogetter` linter).
5. **Wire `CommandService` & `CommandPlugin`**:
   - Inbound requests from `Subscribe`: handle the new `ManagementPlaneRequest` `oneof` branch in `CommandPlugin.handleManagementPlaneRequest()` (`internal/command/command_plugin.go`).
   - Enforce feature gates (`agentConfig.IsFeatureEnabled(...)`) and reject mutating requests when `cp.commandServerType == model.Auxiliary`.
6. **Update mock management plane**:
   - Update `test/mock/grpc/` if integration tests exercise the new RPC/request type.

---

## 3. Adding a Bus Topic, Watcher, or Plugin

### Adding a Topic

1. Add the constant in `internal/bus/topics.go` (`kebab-case` value).
2. Add the topic to `Subscriptions()` on each subscribing `bus.Plugin` and handle it in `Process(ctx, msg)`.
3. If the message belongs to a specific management plane (`Command` vs `Auxiliary`), preserve `ctx` metadata (`logger.ServerTypeContextKey` and `correlation_id`) when calling `messagePipe.Process(ctx, ...)` and filter on `logger.ServerType(ctx)` in `Process()`.
4. Update `Test<Plugin>_Subscriptions` unit tests for every modified plugin.

### Adding a Plugin or Watcher

1. Implement all 6 methods of `bus.Plugin` (`Init`, `Close`, `Info`, `Process`, `Subscriptions`, `Reconfigure`) and assert interface compliance with `var _ bus.Plugin = (*MyPlugin)(nil)`.
2. Protect `agentConfig` reads/writes with a `sync.Mutex` or `sync.RWMutex` because `MessagePipe.Reconfigure()` mutates plugin config concurrently with `Process()`.
3. Track every background goroutine spawned in `Init()` with a `context.CancelFunc` + `sync.WaitGroup`, and block on `wg.Wait()` inside `Close(ctx)` so `goleak` tests pass.
4. Register the plugin in `LoadPlugins()` in `internal/plugin/plugin_manager.go` (or wire a new sub-watcher into `internal/watcher/watcher_plugin.go`).
5. Add `//counterfeiter:generate` + `//go:generate` for new service/operator interfaces and run `go generate ./...`.

---

## 4. Adding an NGINX Plus HTTP API Action

NGINX Plus live API actions (`internal/nginx/nginx_plus_actions.go`) use `github.com/nginx/nginx-plus-go-client/v3`.

### Checklist

1. Add the action message and `NGINXPlusAction` `oneof` entry in `api/grpc/mpi/v1/command.proto` and run `buf generate`.
2. Confirm `CommandPlugin` gates `APIActionRequest` behind `pkgConfig.FeatureAPIAction` and primary `model.Command` server type.
3. Add a `case` in `NginxPlugin.handleNginxPlusActionRequest()` (`internal/nginx/nginx_plugin.go`) -- keep the existing instance existence check and `mpi.InstanceMeta_INSTANCE_TYPE_NGINX_PLUS` guard before dispatching.
4. Implement `Handle<Action>Request` on `APIAction` in `internal/nginx/nginx_plus_actions.go` and the underlying client call on `NginxService` (`internal/nginx/nginx_service.go`).
5. Regenerate `nginxfakes` via `go generate ./internal/nginx/...`.
6. Add unit tests in `internal/nginx/nginx_plugin_test.go` and `nginx_service_test.go` (covering Plus success, OSS rejection, missing instance, and client error) and extend `test/integration/managementplane/api_actions_test.go` if applicable.
