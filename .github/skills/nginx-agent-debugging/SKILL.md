---
name: nginx-agent-debugging
description: 'Debugging and troubleshooting playbooks for NGINX Agent v3: Config Apply and rollback failures, watcher suppression races, gRPC mTLS and HTTP proxy issues, embedded OTel collector errors, and goroutine leaks or data races.'
---

# Debugging and Troubleshooting NGINX Agent

## Runtime Files & Log Locations

| Artifact | Default Path | Dev Target (`make dev`) | What to Inspect |
| --- | --- | --- | --- |
| Agent config | `/etc/nginx-agent/nginx-agent.conf` | `./nginx-agent.conf` | `allowed_directories`, `features`, `command`, `auxiliary_command`, `collector` |
| Agent log | `/var/log/nginx-agent/agent.log` (or stdout) | `build/run/agent.log` | `correlation_id`, `server_type`, `ConfigApply`, `Rollback`, gRPC errors |
| File manifest | `/var/lib/nginx-agent/manifest.json` | `build/run/manifest.json` | Tracked file hashes, sizes, and `referenced` flags |
| Rendered OTel config | `/etc/nginx-agent/opentelemetry-collector-agent.yaml` | `build/run/opentelemetry-collector-agent.yaml` | Generated receivers, processors, exporters, pipelines |
| Debug OTel config | `/var/lib/nginx-agent/opentelemetry-collector-agent-debug.yaml` | `build/run/opentelemetry-collector-agent-debug.yaml` | Final merged OTel Collector config |
| OTel collector log | `/var/log/nginx-agent/opentelemetry-collector-agent.log` | `build/run/otel.log` | Scraper startup errors, OTLP export failures, pipeline errors |
| NGINX error log | `/var/log/nginx/error.log` | Host NGINX `error.log` | Syntax errors (`nginx -t`) and post-reload `[emerg]`/`[alert]`/`[crit]` lines |

---

## Common Failure Playbooks

### 1. Config Apply Failure or Unexpected Rollback

**Symptoms**: Management plane receives `COMMAND_STATUS_FAILURE` or `COMMAND_STATUS_ERROR` ("Config apply failed, rolling back config").

**Trace in order**:

1. **Allowed directory rejection (`model.Error`, no rollback)**:
   - Check `FileManagerService.checkAllowedDirectory()` (`internal/file/file_manager_service.go`). Every file in `ConfigApplyRequest.Overview.Files` (including referenced certs/includes and `unreferenced` files) must reside under `agentConfig.AllowedDirectories` and pass `ValidateFilePath()`.
2. **File transfer / hash mismatch (`model.RollbackRequired`)**:
   - Check whether the file exceeded `client.grpc.max_file_size` (triggers chunked `GetFileStream` via `ChunkedFile()`), whether an external HTTP/HTTPS download failed in `ExternalFileOperator` (look for `ID-1310`), or whether SHA-256 hash verification in `ValidateFileHash()` mismatched.
3. **`nginx -t` validation failure**:
   - Inspect `NginxInstanceOperator.Validate()` (`internal/nginx/nginx_instance_operator.go`) -- parses `nginx -t` stderr. Note `treat_errors_as_warnings` config behavior if non-fatal warnings appear.
4. **Post-reload error-log failure**:
   - Even if `nginx -t` succeeds, `NginxInstanceOperator.Reload()` tails `error.log` via `nginx_log_tailer_operator.go` for `nginx_reload_monitoring_period` (default `10s`) and checks worker PID turnover (`nginx_instance_process_operator.go`). Any `[emerg]`/`[crit]`/`[error]` log line during that window triggers rollback unless ignored/treated as warning.
5. **Manifest drift (`manifest.json`)**:
   - Compare on-disk files with `manifest.json` (protected by `manifestLock`). Corrupted or stale manifest state affects `DetermineFileActions()` delete/update decisions.

### 2. Watcher Loops or Dropped File Updates

**Symptoms**: Config apply triggers a redundant `NginxConfigUpdateTopic` upload, or out-of-band file edits on disk are ignored after a failed apply.

**Diagnosis**:

- Check `Watcher` (`internal/watcher/watcher_plugin.go`):
  - On `ConfigApplyRequestTopic`, `Watcher` appends `instanceID` to `instancesWithConfigApplyInProgress` and disables `fileWatcherService` + `instanceWatcherService`.
  - Every exit path of `NginxPlugin.handleConfigApplyRequest()` **must** call `completeConfigApply()`, which publishes `EnableWatchersTopic`. If a new error return skips `completeConfigApply()`, watchers stay permanently disabled!
  - Mid-apply contexts queued in `pendingNginxConfigContexts[instanceID]` are flushed in `handleEnableWatchers()`.

### 3. gRPC MPI Connection, mTLS, or Proxy Failures

**Symptoms**: Agent repeatedly logs connection backoff errors, or responses go to the wrong management plane.

**Diagnosis**:

1. **TLS / Token credentials** (`internal/grpc/credentials.go`, `certificates.go`):
   - Verify `command.tls.{cert,key,ca,server_name,skip_verify}` and `command.auth.{token,tokenpath}`.
   - Credential rotation is watched by `CredentialWatcherService` (`internal/watcher/credentials/`), which creates a new `GrpcConnection` and emits `ConnectionResetTopic`. Check that both `CommandPlugin` and `NginxPlugin` reset their clients cleanly.
2. **HTTP CONNECT Proxy** (`internal/grpc/proxy_dialer.go`):
   - If `command.server.proxy.url` is set, trace `proxy_auth_method` (`basic` vs `bearer`), `no_proxy` matching, and `proxy.tls` settings separately from the target gRPC server's TLS config.
3. **Dual-plane mix-up (`Command` vs `Auxiliary`)**:
   - Check `server_type` in `slog` output. Missing `logger.ServerTypeContextKey` on `ctx` causes `CommandPlugin.Process()` (`logger.ServerType(ctxWithMetadata) == cp.commandServerType.String()`) to either drop or misroute messages.

### 4. Embedded OTel Collector Not Emitting Metrics

**Symptoms**: Collector doesn't start, crashes on reconfigure, or metrics are missing.

**Diagnosis**:

1. Check startup gates in `addCollectorPlugin()` (`internal/plugin/plugin_manager.go`): both `features` containing `metrics` **and** `agentConfig.IsACollectorExporterConfigured()` must be true.
2. Inspect rendered `<lib_dir>/opentelemetry-collector-agent.yaml` (and `opentelemetry-collector-agent-debug.yaml`) for invalid YAML indentation or missing receiver endpoints (`stub_status` / Plus API `location` & `listen` parsed by `internal/datasource/config/`).
3. Check `collector.log.path` (`level: DEBUG`) for scraper connection errors (e.g., NGINX `stub_status` returning 403/404 or Unix socket permission denied in rootless mode).

### 5. Data Races and Goroutine Leaks

**Symptoms**: `make race-condition-test` reports `WARNING: DATA RACE`, or `TestMain` fails with `goleak: found unexpected goroutines`.

**Diagnosis**:

- **Data races**: Check shared `*config.Config` access across `Reconfigure()` and `Process()` (`agentConfigMutex`), `manifestLock` across primary/auxiliary `NginxPlugin`, and `subscribeMutex` / `watcherMutex`.
- **Goroutine leaks**: Trace every `go func()` in `Init()`, `Watch()`, `Subscribe()`, and `LogTailerOperator.Tail()`. Ensure `ctx` cancellation breaks every select/read loop and `Close()` waits on the `sync.WaitGroup`.

---

## Local Interactive Debugging Harness

Run the mock management plane and agent locally in two terminals without building packages:

```bash
# Terminal 1: Start mock management plane gRPC + REST control API
make run-mock-management-grpc-server \
  MOCK_MANAGEMENT_PLANE_GRPC_ADDRESS=127.0.0.1:9092 \
  MOCK_MANAGEMENT_PLANE_API_ADDRESS=127.0.0.1:9093

# Terminal 2: Run agent from source (writes logs & OTel config under ./build/run/)
make dev
```

For race-instrumented interactive debugging, run `make race-condition-dev`.
