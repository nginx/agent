![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/nginx/agent)
![GitHub Release](https://img.shields.io/github/v/release/nginx/agent)
![GitHub License](https://img.shields.io/github/license/nginx/agent)
![Contributions Welcome](https://img.shields.io/badge/contributions-welcome-brightgreen.svg?style=flat)
![coverage](https://raw.githubusercontent.com/nginx/agent/badges/.badges/v3/coverage.svg)

# F5 NGINX Agent

F5 NGINX Agent is a lightweight companion service that runs alongside NGINX (OSS or Plus) on a host or inside a container. It gives a management server a safe, automated way to manage and monitor your NGINX instances:

- **Instance discovery & health** - Finds running NGINX, NGINX Plus, and NGINX App Protect processes and reports their status and health.
- **Safe remote config updates** - Writes updated config files only inside allowed directories, tests them with `nginx -t`, reloads NGINX, checks error logs, and automatically rolls back if anything fails.
- **Real-time metrics & security logs** - Runs an embedded OpenTelemetry Collector to export host, container, NGINX, TLS certificate, and App Protect metrics and logs.
- **NGINX Plus API actions** - Optionally lets the management server read and update live NGINX Plus upstream servers.

## How it works

```mermaid
flowchart LR
    MP["Management Server<br/>(gRPC control plane)"]
    Metrics["Metrics / Logs Backend<br/>(OTLP or Prometheus)"]

    subgraph Machine["Host or Container"]
        Agent["NGINX Agent<br/>(Command, NGINX, Watcher & Collector plugins)"]
        NGINX["NGINX / NGINX Plus<br/>& Config Files"]
    end

    MP <-->|gRPC commands & files| Agent
    Agent <-->|discover, test, reload, scrape| NGINX
    Agent -->|metrics & security logs| Metrics
```

For the full picture of how the internal plugins, message bus, watchers, config apply, and collector work, see the design docs:

- [Architecture Overview](docs/architecture/README.md) - Plugins, internal message bus, watchers, and read-only auxiliary servers.
- [Config Apply](docs/architecture/config_apply.md) | [Rollback](docs/architecture/config_apply_rollback.md) | [Status States](docs/architecture/config_apply_state.md) - How remote configuration changes are applied and rolled back safely.
- [Metrics and Logs Collector](docs/architecture/collector.md) - How the embedded OpenTelemetry Collector discovers sources and exports telemetry.
- [Feature Flags](docs/features/features.md) - Available features, defaults, and how to toggle them.
- [Repository Layout](docs/architecture/layout.md) - Where everything lives in this repo.
- [gRPC Protocol Reference](docs/proto/protos.md) - Generated docs for the gRPC services and protobuf messages.

## Where NGINX Agent is used

NGINX Agent is used both standalone and as a building block across the NGINX open-source ecosystem:

- **[NGINX](https://github.com/nginx/nginx) (OSS & Plus)** - Runs alongside standalone NGINX instances on VMs, bare metal, or containers for remote config management, health checks, and telemetry.
- **[NGINX Gateway Fabric (NGF)](https://github.com/nginx/nginx-gateway-fabric)** - Runs inside each NGF data-plane pod. The NGF control plane pushes NGINX configs and Plus API actions to the agent over its gRPC API (`api/grpc/mpi/v1`), while an optional read-only `auxiliary_command` connection can report visibility and metrics to a secondary management server.
- **[NGINX Ingress Controller (NIC)](https://github.com/nginx/kubernetes-ingress)** - Shipped in NIC images and optionally started (`-agent`) alongside NGINX to report instance status, configuration, and metrics to a management server while Kubernetes stays in charge of Ingress configuration.
- **Related NGINX Go libraries** - Under the hood, NGINX Agent builds on [nginx-plus-go-client](https://github.com/nginx/nginx-plus-go-client) (NGINX Plus API) and [nginx-prometheus-exporter](https://github.com/nginx/nginx-prometheus-exporter) (`stub_status` scraping), and exposes reusable helpers under [`pkg/`](pkg/) and [`api/grpc/`](api/grpc/) for other Go control planes.

## Installation

You can install **NGINX Agent** using one of the following methods:

1. **Official documentation**  
   Follow the step-by-step guide to add and configure instances:  
   [How to add an instance](https://docs.nginx.com/nginx-one/how-to/nginx-configs/add-instance/)

2. **GitHub releases**  
   Download the latest binaries or packages directly from the GitHub releases page:  
   [NGINX Agent GitHub releases](https://github.com/nginx/agent/releases)

3. **Installation and upgrade guide**  
   Access detailed instructions to install or upgrade NGINX Agent v3 from the official F5 documentation:  
   [NGINX Agent Installation Guide](https://docs.f5.com/nginx-one-console/agent/install-upgrade/)

### Docker images

Pre-built NGINX Open Source images with NGINX Agent v3 are available at `docker-registry.nginx.com/nginx/agentv3`:

```sh
docker pull docker-registry.nginx.com/nginx/agentv3:latest
```

Essential tags to get started:

| Tag | Description |
| --- | --- |
| `latest` | Latest NGINX mainline (Debian) with NGINX Agent v3 |
| `alpine` | Latest NGINX mainline (Alpine) with NGINX Agent v3 |
| `stable` | Latest NGINX stable (Debian) with NGINX Agent v3 |
| `stable-alpine` | Latest NGINX stable (Alpine) with NGINX Agent v3 |

Explicit `mainline` / `mainline-alpine` tags and pinned NGINX version tags (for example `1.30` or `1.30-alpine`) are also available.

## Quick configuration

By default, the agent reads `/etc/nginx-agent/nginx-agent.conf` (or `./nginx-agent.conf` when running locally). A minimal config to connect to a management server looks like:

```yaml
log:
  level: info
  path: /var/log/nginx-agent/

allowed_directories:
  - /etc/nginx
  - /etc/app_protect
  - /usr/local/etc/nginx

command:
  server:
    host: "<management-server-host>"
    port: 443
  auth:
    token: "<your-auth-token>"
  tls:
    skip_verify: false
```

Every setting can also be passed as an environment variable with the `NGINX_AGENT_` prefix (for example `NGINX_AGENT_LOG_LEVEL=debug` or `NGINX_AGENT_FEATURES=configuration,metrics`) or as a CLI flag. Run `nginx-agent --help` to see all options.

## Local development

Prerequisites: Go (see `go.mod` for the exact version) and `make`.

| Command | What it does |
| --- | --- |
| `make build` | Build the `./build/nginx-agent` binary |
| `make unit-test` | Run unit tests and generate a coverage report |
| `make race-condition-test` | Run unit tests with Go's race detector |
| `make lint` | Run `go vet`, `golangci-lint`, and `buf generate` |
| `make format` | Format Go code with `gofumpt` |
| `make dev` | Run the agent locally with debug collector settings |
| `make run-mock-management-grpc-server` | Start a local mock management server for testing |
| `make help` | List all available Make targets |

See [CONTRIBUTING.md](CONTRIBUTING.md) for PR guidelines and commit conventions.

## Useful links

- [v3 - Official NGINX Agent documentation](https://docs.f5.com/nginx-one-console/agent/)
- [v2 - Official NGINX Agent documentation](https://docs.f5.com/nginx-agent/)
- [F5 Support](https://my.f5.com/manage/s/)

## Community

If you have questions or want to get involved, join the [NGINX Community](https://community.nginx.org/).
