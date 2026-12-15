---
name: nginx-agent-otel-metrics
description: 'Embedded OpenTelemetry Collector, Weaver metric catalogs, mdatagen codegen, custom receivers/processors, and otelcol.tmpl in NGINX Agent v3. Use when modifying catalog/, internal/collector/, or debugging OTel metrics and WAF logs.'
---

# NGINX Agent OpenTelemetry Collector & Metrics

## Architecture & Runtime Gates (`internal/collector/`)

- **Startup gate** (`plugin_manager.go` -> `addCollectorPlugin`): requires **both** `metrics` in `features` and `agentConfig.IsACollectorExporterConfigured()`.
- **Registered custom components** (`factories.go` -> `OTelComponentFactories()`):
  - Receivers: `nginx` (`stub_status` + `access.log`), `nginxplus` (Plus HTTP API), `certificate` (TLS `not_after`), `container_metrics` (cgroups v1/v2 CPU & memory).
  - Processor: `securityviolationsfilter` (NAP WAF syslog & gRPC security logs). *Trap*: `logsgzipprocessor` and `securityviolationsprocessor` exist in `internal/collector/` but are **not** registered in `factories.go`.
- **Config & Debug**: `settings.go` + `otelcol.tmpl` write `collector.config_path` (`0600`, default `/etc/nginx-agent/opentelemetry-collector-agent.yaml`) and `<lib_dir>/opentelemetry-collector-agent-debug.yaml` (`build/run/` under `make dev`). Re-renders and restarts under `restartMutex` on `ResourceUpdateTopic`, `NginxConfigUpdateTopic`, or `Reconfigure()`.

## Two-Tier Metadata Codegen (Never Hand-Edit `internal/metadata/**`)

| Receiver | Source of Truth | Command |
| --- | --- | --- |
| `nginxreceiver`, `nginxplusreceiver` | `catalog/{nginx,nginxplus}/{metrics,registry}.yaml` | `make nginx-metadata-gen` / `make nginxplus-metadata-gen` (runs Docker/Podman `otel/weaver` pinned in `dependencies.Dockerfile` -> overwrites receiver `metadata.yaml` -> runs `mdatagen`) |
| `certificatereceiver`, `containermetricsreceiver` (+ scrapers) | Receiver's own `metadata.yaml` | `go generate ./internal/collector/<receiver>/...` (`mdatagen` directly) |

*Trap*: Editing `nginxreceiver/metadata.yaml` or `nginxplusreceiver/metadata.yaml` directly will be overwritten by `make generate`.

## Checklist & Gotchas

1. **New OSS/Plus metric**: Edit `catalog/{nginx,nginxplus}/*.yaml` -> run `make *-metadata-gen` -> record via `s.mb.Record<Metric>DataPoint(...)` in scraper -> update receiver unit tests and `test/integration/metrics/` (`metrics_test.go`, `metrics_utils.go`).
2. **`otelcol.tmpl` edits**: Quote string fields (`"{{- .Field -}}"`) and preserve indentation for both single-instance (`nginx:`) and multi-instance (`nginx/{{ .InstanceID }}:`) blocks; validate in `settings_test.go` / `build_test.go`.
3. **NAP syslog timestamps**: `otel_collector_plugin.go` transforms ISO-8601 to UTC RFC 3164 (`Jan _2 15:04:05`, space-padded single-digit day) -- cover changes in `nap_syslog_timestamp_test.go`.
4. **Linter & leaks**: Alias `go.opentelemetry.io/otel/sdk/metric` as `metricSdk` (`importas`). Every receiver runs `goleak.VerifyTestMain(m)` (`generated_package_test.go`) -- close tailers and `http.Transport.CloseIdleConnections()` in `Shutdown()`.
