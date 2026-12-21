---
name: nginx-agent-add-feature
description: 'Checklists for adding config/env options, MPI gRPC protobuf RPCs/messages, MessagePipe topics/plugins, and NGINX Plus API actions in NGINX Agent v3.'
---

# Adding Features to NGINX Agent

Multi-layer implementation order: `.proto` + `buf generate` -> `pkg/` & `internal/config/` -> `internal/model/` & `datasource/` -> services/operators + `go generate` fakes -> `bus`/`plugin` -> `catalog/` Weaver -> tests -> `make lint && make format`.

## 1. Config Option or Feature Flag (`internal/config/`)

1. *(If feature gate)* Add constant in `pkg/config/features.go` and `DefaultFeatures()` in `defaults.go`.
2. Add Viper key in `flags.go` (`pre(ParentKey) + "my_option"` -- `KeyDelimiter = "_"` auto-binds `NGINX_AGENT_<UPPER_KEY>`) and default `DefMyOption` in `defaults.go`.
3. Add struct field in `types.go` with `tagalign` order (`json`, `yaml`, `yml`, `toml`, `mapstructure`, `binding`, `validate`).
4. Register flag/default in `registerFlags()` (`config.go` -- unregistered `NGINX_AGENT_*` vars trigger deprecation warnings in `checkDeprecatedEnvVars()`) and resolve/validate in `ResolveConfig()` (use `isAllowedDir()` / `resolveAllowedDirectories()` for path options).
5. *(If remote-configurable)* Map in `mapper.go` (`FromAgentRemoteConfigProto` and any relevant `To*Proto` helper).
6. Update `nginx-agent.conf` (commented), `test/types/config.go` (`AgentConfig()`), and `config_test.go` / `mapper_test.go`.

## 2. MPI gRPC Message or RPC (`api/grpc/mpi/v1/`)

1. Edit `command.proto`, `common.proto`, or `files.proto` with `buf/validate/validate.proto` (`[(buf.validate.field)...]`). Never reuse/renumber tags (`reserved N;`).
2. Run `make generate` (or `buf generate` in `api/grpc/` using the `BUF` version in `Makefile.tools` -- updates `*.pb*.go` and `docs/proto/protos.md`), plus `go generate ./api/grpc/mpi/v1/...` if service RPCs changed.
3. Update builders in `internal/datasource/proto/` and `test/protos/`. Always use `GetField()` getters (`protogetter`).
4. Handle in `CommandPlugin.monitorSubscribeChannel()` (`internal/command/command_plugin.go`): enforce `IsFeatureEnabled(...)` and block mutating requests when `commandServerType == model.Auxiliary`.
5. Update `test/mock/grpc/` if covered by integration tests.

## 3. Bus Topic, Watcher, or Plugin

- **Topic**: Add constant in `internal/bus/topics.go` -> add to `Subscriptions()` and `Process()` -> preserve `ctx` (`logger.ServerTypeContextKey`, `correlation_id`) and filter `logger.ServerType(ctx)` when plane-scoped -> update `Test<Plugin>_Subscriptions`.
- **Plugin/Watcher**: Implement all 6 `bus.Plugin` methods (`var _ bus.Plugin = (*MyPlugin)(nil)`); guard `agentConfig` with a mutex (`Reconfigure()` runs concurrently with `Process()`); cancel and `WaitGroup.Wait()` all goroutines in `Close(ctx)` (`goleak`); wire in `internal/plugin/plugin_manager.go` (`LoadPlugins()`); generate `counterfeiter` fakes (`go generate ./...`).

## 4. NGINX Plus HTTP API Action (`internal/nginx/`)

1. Add message + `NGINXPlusAction` `oneof` in `api/grpc/mpi/v1/command.proto` and run `buf generate`.
2. Add `case` in `NginxPlugin.handleNginxPlusActionRequest()` (`nginx_plugin.go`) **after** the existing nil-instance and `INSTANCE_TYPE_NGINX_PLUS` guards (`CommandPlugin` already gates `FeatureAPIAction` + `model.Command`).
3. Implement handler in `nginx_plus_actions.go` (`APIAction`) and client method in `nginx_service.go` (`nginx-plus-go-client/v3`), run `go generate ./internal/nginx/...`, and test Plus success + OSS rejection.
