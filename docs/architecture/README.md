# NGINX Agent Architecture

NGINX Agent is a small Go program that runs alongside NGINX on a host or inside a container. It keeps a management server (such as NGINX One Console) up to date on your NGINX instances, applies configuration changes safely, and sends performance metrics and security logs.

## How the pieces fit together

Inside the agent, independent **plugins** talk to each other through an in-memory **message bus** (`internal/bus`). Plugins do not call each other directly - they publish events on topics and react to the topics they subscribe to.

```mermaid
flowchart LR
    subgraph Control["Management Servers (External)"]
        MP["Primary Management Plane<br/>(gRPC: read & write)"]
        Aux["Auxiliary Management Plane<br/>(optional gRPC: read-only)"]
        OTLP["Metrics / Logs Backend<br/>(OTLP or Prometheus)"]
    end

    subgraph Agent["NGINX Agent"]
        Cmd["Command Plugin<br/>(primary & optional auxiliary)"]
        Bus(("Message Bus"))
        Nginx["NGINX Plugin<br/>(files, reload, Plus API)"]
        Watch["Watcher Plugin<br/>(instances, health, files, creds)"]
        Col["Collector Plugin<br/>(embedded OpenTelemetry)"]
    end

    subgraph Local["Host or Container"]
        Proc["NGINX / NGINX Plus<br/>& App Protect"]
        Disk["Config & Cert Files<br/>(/etc/nginx, ...)"]
    end

    MP <-->|gRPC| Cmd
    Aux <-->|gRPC read-only| Cmd
    Cmd <--> Bus
    Bus <--> Nginx
    Bus <--> Watch
    Bus --> Col

    Nginx <-->|write, test, reload, API| Proc
    Nginx <-->|read, write, backup| Disk
    Watch -->|inspect processes & health| Proc
    Watch -->|watch changes| Disk
    Col -->|scrape metrics & logs| Proc
    Col -->|export telemetry| OTLP
```

## Core plugins

Plugins are registered at startup in [`internal/plugin/plugin_manager.go`](../../internal/plugin/plugin_manager.go) based on your configuration:

| Plugin | When it loads | What it does |
| --- | --- | --- |
| **Command** (`command`) | Primary `command` server is configured | Opens a gRPC connection to the management server, registers the host/container and NGINX instances, reports health/status, and receives remote commands. |
| **Auxiliary Command** (`auxiliary-command`) | Optional `auxiliary_command` server is configured | Same as Command, but **read-only**. It can report status, health, and upload configs, and rejects write commands like config apply or API actions. |
| **NGINX** (`nginx` / `auxiliary-nginx`) | Paired with each configured Command plugin | Handles file transfers (`FileManagerService`), applies and rolls back NGINX configs (`NginxService`), updates static content, and runs NGINX Plus API actions. |
| **Watcher** (`watcher`) | Always loaded | Runs background monitors that detect changes on the machine and publish them to the message bus. |
| **Collector** (`collector`) | `metrics` feature is on and an exporter is configured | Runs an embedded OpenTelemetry Collector to gather host, container, NGINX, certificate, and App Protect telemetry. |

## Background watchers

The Watcher plugin runs four small background loops:

1. **Instance watcher** - Periodically scans running processes to find NGINX, NGINX Plus, and NGINX App Protect instances, parses their config files, and notifies other plugins when something changes.
2. **Health watcher** - Checks whether discovered NGINX instances are healthy and reports changes (or answers on-demand health checks).
3. **File watcher** - Watches NGINX config and certificate files on disk (when the `file-watcher` feature is on) and triggers a re-parse when local edits happen. Paused automatically during a remote config apply.
4. **Credential watcher** - Watches TLS certificate/key files and auth token files for the command servers. When they rotate on disk, it opens a fresh gRPC connection and notifies plugins to reset.

## Runtime updates

A primary management server can send an `UpdateAgentConfigRequest` over gRPC to change the agent's **log level/path** or **labels** without restarting the process. The message bus applies those updates to all plugins and rolls them back if any plugin fails to reconfigure.

## Design docs

- [Repository Layout](layout.md) - Where code, protos, tests, and metric catalogs live.
- [Config Apply](config_apply.md) - How remote configuration updates are written, tested, and reloaded.
- [Config Apply Rollback](config_apply_rollback.md) - How failed config updates are undone safely.
- [Config Apply States](config_apply_state.md) - The status messages sent back to the management server.
- [Metrics and Logs Collector](collector.md) - How the embedded OpenTelemetry Collector discovers sources and exports data.
- [Feature Flags](../features/features.md) - How to enable or disable agent capabilities.
- [gRPC Protocol Reference](../proto/protos.md) - Generated documentation for the gRPC services and protobuf messages.
