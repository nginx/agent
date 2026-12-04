---
name: nginx-agent-otel-metrics
description: 'Embedded OpenTelemetry Collector architecture, Weaver metric catalogs, mdatagen code generation, custom receivers/processors, and otelcol.tmpl rendering in NGINX Agent v3. Use when adding or modifying metrics, receivers, processors, or OTel collector config.'
---

# NGINX Agent OpenTelemetry Collector & Metrics

## Architecture Overview

When `metrics` is enabled in `features` (`pkg/config/features.go`) and at least one exporter is configured, `LoadPlugins()` starts the `Collector` bus plugin (`internal/collector/otel_collector_plugin.go`), which embeds `go.opentelemetry.io/collector/otelcol` in-process.

- **Component registration** (`internal/collector/factories.go` -> `OTelComponentFactories()`):
  - **Custom receivers**:
    - `nginx` (`internal/collector/nginxreceiver`) -- scrapes NGINX OSS `stub_status` + tails `access.log`
    - `nginxplus` (`internal/collector/nginxplusreceiver`) -- scrapes NGINX Plus HTTP API via `nginx-plus-go-client/v3`
    - `certificate` (`internal/collector/certificatereceiver`) -- emits TLS certificate expiry metrics (`not_after`)
    - `container_metrics` (`internal/collector/containermetricsreceiver`) -- scrapes cgroups v1/v2 CPU (`cpuscraper`) and memory (`memoryscraper`)
  - **Upstream receivers**: `hostmetrics`, `otlp`, `tcplog`, `filelog`
  - **Custom processors**:
    - `securityviolationsfilter` (`internal/collector/securityviolationsfilterprocessor`) -- active processor registered in `factories.go` and wired in `otelcol.tmpl` for NGINX App Protect (NAP) WAF syslog and gRPC security violation logs.
    - *Note*: `logsgzipprocessor` and `securityviolationsprocessor` exist under `internal/collector/` with unit/benchmark tests, but are **not** registered in `factories.go`.
  - **Upstream processors**: `attributes`, `batch`, `deltatorate`, `filter`, `memory_limiter`, `redaction`, `resource`, `transform`
  - **Exporters & extensions**: `debug`, `prometheus`, `otlp` (gRPC), `otlphttp`; `headers_setter`, `health_check`, `pprof`
- **Config rendering** (`internal/collector/settings.go` + `internal/collector/otelcol.tmpl`):
  - Renders `collector.config_path` (default `/etc/nginx-agent/opentelemetry-collector-agent.yaml`, `0600` perms) and merges any `collector.additional_config_paths`.
  - Writes a merged debug snapshot to `<lib_dir>/opentelemetry-collector-agent-debug.yaml` when inspected/validated.
- **Dynamic lifecycle**:
  - Subscribes to `ResourceUpdateTopic` and `NginxConfigUpdateTopic`, and implements `Reconfigure()`.
  - When NGINX instances, stub_status/Plus API endpoints, SSL certs, or NAP `security_log` directives (`syslog:server=...` or gRPC) change, the collector re-renders its config and restarts under `restartMutex` (`initMutex` guards `otelcol.NewCollector`).

---

## Two-Tier Metric Metadata Codegen

Never hand-edit `internal/metadata/**` or `generated_package_test.go` in any receiver. Notice there are **two different sources of truth** depending on the receiver:

| Receiver | Source of Truth | Generator Command | Uses Weaver (Docker)? |
| --- | --- | --- | --- |
| `nginxreceiver` | `catalog/nginx/metrics.yaml` + `catalog/nginx/registry.yaml` | `make nginx-metadata-gen` | **Yes** (`otel/weaver` -> writes `nginxreceiver/metadata.yaml` -> runs `go generate` / `mdatagen`) |
| `nginxplusreceiver` | `catalog/nginxplus/metrics.yaml` + `catalog/nginxplus/registry.yaml` | `make nginxplus-metadata-gen` | **Yes** (`otel/weaver` -> writes `nginxplusreceiver/metadata.yaml` -> runs `go generate` / `mdatagen`) |
| `certificatereceiver` | `internal/collector/certificatereceiver/metadata.yaml` | `go generate ./internal/collector/certificatereceiver/...` | No (`mdatagen` directly) |
| `containermetricsreceiver` (+ `cpuscraper`, `memoryscraper`) | Each package's own `metadata.yaml` | `go generate ./internal/collector/containermetricsreceiver/...` | No (`mdatagen` directly) |

`dependencies.Dockerfile` pins the `otel/weaver` image tag parsed by `Makefile.weaver`, and `Makefile.weaver` auto-detects `docker` vs `podman` (`--userns=keep-id` on Podman).

---

## Adding or Modifying an NGINX OSS / Plus Metric

1. **Update the Weaver catalog**:
   - Edit `catalog/nginx/metrics.yaml` (and `catalog/nginx/registry.yaml` if adding new attribute definitions) or the `catalog/nginxplus/` equivalents.
   - Follow OpenTelemetry semantic convention schema (`id`, `type: metric`, `metric_name`, `unit`, `stability`, `instrument`, `brief`, `attributes`).
2. **Regenerate metadata & Go builders**:
   ```bash
   make nginx-metadata-gen      # for catalog/nginx
   make nginxplus-metadata-gen  # for catalog/nginxplus
   ```
   Verify both `internal/collector/<name>receiver/metadata.yaml` and `internal/collector/<name>receiver/internal/metadata/*.go` updated cleanly.
3. **Record the metric in the scraper**:
   - Call `s.mb.Record<MetricName>DataPoint(now, val, attrs...)` inside `internal/collector/nginxreceiver/` or `internal/collector/nginxplusreceiver/`.
4. **Update tests**:
   - Add unit tests in the receiver package (note: `generated_package_test.go` enforces `goleak.VerifyTestMain(m)`, so close every scraper/tailer in tests).
   - Update expected metric lists in `test/integration/metrics/metrics_test.go` and `test/integration/utils/metrics_utils.go` if integration assertions enumerate emitted metrics.

---

## Modifying `otelcol.tmpl` or Adding a Collector Component

1. **Register the factory** (if adding a new component) in `internal/collector/factories.go` and verify in `factories_test.go`.
2. **Extend config structs** in `internal/config/types.go`, flags/defaults in `internal/config/`, and template rendering inputs in `internal/collector/settings.go`.
3. **Update `internal/collector/otelcol.tmpl`**:
   - Ensure YAML indentation is exact under both single-instance (`nginx:`) and multi-instance (`nginx/<instanceID>:`) branches.
   - Escape or quote string values (`"{{- .Field -}}"`) so paths or hostnames cannot break YAML structure.
4. **Verify**:
   - Add rendering + `otelcol` config validation test cases in `internal/collector/settings_test.go`, `build_test.go`, and `otel_collector_plugin_test.go`.
   - Note `.golangci.yml` `importas` rule: if importing `go.opentelemetry.io/otel/sdk/metric`, alias it as `metricSdk`.

---

## Gotchas

- **Editing `nginxreceiver/metadata.yaml` or `nginxplusreceiver/metadata.yaml` directly**: Your edits will be overwritten the next time `make generate` or `make *-metadata-gen` runs. Edit `catalog/{nginx,nginxplus}/*.yaml` instead.
- **NAP WAF syslog timestamps**: `otel_collector_plugin.go` injects `timestampConversionExpression` (`transform` processor) to convert ISO-8601 timestamps to UTC RFC 3164 (`Jan _2 15:04:05` with space-padded single-digit days) before syslog parsing -- test edge cases in `nap_syslog_timestamp_test.go`.
- **Goroutine leaks in receivers**: All custom receivers ship `generated_package_test.go` with `goleak.VerifyTestMain(m)`. Any file tailer or HTTP client transport created in `Start()` must be shut down in `Shutdown()` (`CloseIdleConnections()` on `http.Transport`).
