# NGINX Agent Feature Flags

Feature flags let you turn major agent capabilities on or off. This is useful when you want a smaller footprint or stricter limits on what the agent is allowed to do on a machine.

## Available features

Defined in [`pkg/config/features.go`](../../pkg/config/features.go) with defaults in [`internal/config/defaults.go`](../../internal/config/defaults.go):

| Feature | Default | What it controls |
| --- | --- | --- |
| `configuration` | On | Remote config changes: config apply, config upload, and content update requests from the management server. |
| `certificates` | On | Includes TLS certificate details when parsing NGINX configuration files. |
| `metrics` | On | Runs the embedded OpenTelemetry Collector for host, container, NGINX, and certificate metrics. |
| `file-watcher` | On | Watches NGINX config and certificate files on disk for local changes and syncs updates to the management server. |
| `logs-nap` | On *(experimental)* | Collects NGINX App Protect security logs over syslog via the embedded collector. |
| `api-action` | Off | Allows the management server to run live NGINX Plus API actions (such as reading or updating upstream servers). |

> Important: Setting `features` replaces the default list rather than adding to it. Include every feature you want enabled.

## How to configure features

You can set features in the config file, via an environment variable, or with a CLI flag (CLI flags override environment variables, which override the config file).

### Config file (`nginx-agent.conf`)

```yaml
features:
  - configuration
  - certificates
  - metrics
  - file-watcher
  - logs-nap
  - api-action
```

### Environment variable

```bash
export NGINX_AGENT_FEATURES="configuration,certificates,metrics,file-watcher"
```

### CLI flag

```bash
nginx-agent --features=configuration,certificates,metrics,file-watcher
```

## How it works in code

- Feature flags are loaded once at startup into `config.Config.Features` (using Cobra and Viper).
- Plugins check `agentConfig.IsFeatureEnabled(<feature>)` before starting a service or handling a request. For example, if `configuration` is disabled, `CommandPlugin` rejects incoming `ConfigApplyRequest`, `ConfigUploadRequest`, and `ContentUpdateRequest` messages with `COMMAND_STATUS_FAILURE`.
- Changing `features` requires restarting the agent. Remote `UpdateAgentConfigRequest` gRPC messages only update `log` settings and `labels` at runtime.
