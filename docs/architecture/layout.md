# Repository Layout

This guide shows where everything lives in the NGINX Agent repository so you can find code quickly.

## Top-level directories

| Directory | What is in it |
| --- | --- |
| `cmd/agent/` | Entry point (`main.go`) that starts the agent and handles OS shutdown signals. |
| `internal/` | Private application code (plugins, watchers, config loading, gRPC client, collector). Not meant to be imported by other Go projects. |
| `pkg/` | Reusable Go packages that external projects can import (feature names, file helpers and streaming, host info, process inspection, ID generation, self-signed TLS certs). |
| `api/grpc/` | Protobuf definitions (`mpi/v1/*.proto`), Buf config, and generated Go/gRPC code. |
| `catalog/` | OpenTelemetry Weaver metric definitions for NGINX OSS and NGINX Plus. |
| `docs/` | Architecture docs, feature docs, and generated protobuf docs. |
| `test/` | Integration tests, load tests, Dockerfiles, and mock servers (including a mock gRPC management plane at `test/mock/grpc/cmd/main.go` and a mock collector under `test/mock/collector/`). |
| `scripts/` | Packaging configs (deb/rpm/apk), SELinux policies, logrotate config, and helper scripts. |
| `templates/` | Templates used by tooling and code generation. |
| `build/` | Local build outputs (binaries, packages, coverage reports). Not tracked in git. |
| `.github/` | GitHub Actions CI, security, and release workflows. |

## Inside `internal/`

| Package | Responsibility |
| --- | --- |
| `internal/app.go` | Wires config loading, the message bus, and plugins together. |
| `internal/bus/` | In-memory publish/subscribe message bus and topic definitions. |
| `internal/plugin/` | Decides which plugins to load from the resolved configuration. |
| `internal/command/` | Connects to primary and auxiliary management servers over gRPC and routes incoming requests. |
| `internal/nginx/` | Validates and reloads NGINX configs, tails error logs, and calls the NGINX Plus API. |
| `internal/file/` | Downloads, uploads, backs up, rolls back, and tracks config files via `manifest.json`. |
| `internal/watcher/` | Background watchers for instances, health, config files, and rotating credentials. |
| `internal/collector/` | Embedded OpenTelemetry Collector plus custom receivers (NGINX, NGINX Plus, container metrics, certificates) and processors. |
| `internal/datasource/` | Low-level helpers that parse NGINX configs, inspect certificates, tail logs, and build protobuf messages. |
| `internal/config/` | CLI flags (Cobra), config file and env var loading (Viper), defaults, and validation. |
| `internal/grpc/` | gRPC dialer, TLS/auth setup, and HTTP proxy support. |
| `internal/model/` | Shared internal structs (config context, manifest entries, file cache). |
| `internal/backoff/` & `internal/logger/` | Retry backoff helpers and structured logging (`slog`). |
