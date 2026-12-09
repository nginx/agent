# Config Apply

When the primary management server pushes a new NGINX configuration, NGINX Agent applies it safely in stages: it pauses local watchers, backs up existing files, writes the new files, tests them with `nginx -t`, reloads NGINX, and watches the error logs before reporting success. If anything goes wrong after files are touched, it [rolls back automatically](config_apply_rollback.md).

> Read-only auxiliary management servers cannot trigger a config apply, and requests are rejected if the `configuration` [feature flag](../features/features.md) is disabled.

## How plugins coordinate

The `CommandPlugin` receives the gRPC request and broadcasts it on the message bus. Two plugins react:

- **`WatcherPlugin`** pauses file and instance watching so the agent does not mistake its own file writes for local user edits.
- **`NginxPlugin`** owns both file updates (`FileManagerService`) and NGINX validation/reloading (`NginxService`). When finished, it clears backup files, tells `WatcherPlugin` to resume (`EnableWatchersTopic`), and sends the final status back through `CommandPlugin`.

```mermaid
sequenceDiagram
    participant Cmd as Command Plugin
    participant Bus as Message Bus
    participant Watch as Watcher Plugin
    participant Nginx as NGINX Plugin
    participant Files as File Manager Service
    participant Svc as NGINX Service

    Cmd ->> Bus: ConfigApplyRequestTopic
    Bus ->> Watch: ConfigApplyRequestTopic
    Watch ->> Watch: Pause file & instance watchers
    Bus ->> Nginx: ConfigApplyRequestTopic

    Nginx ->>+ Files: ConfigApply(request)
    Files ->> Files: Check allowed directories & permissions
    Files ->> Files: Determine actions (Add, Update, Delete, External)
    Files ->> Files: Back up old files, download & move new files, update manifest
    Files -->>- Nginx: writeStatus, error

    alt No changes needed
        Nginx ->> Files: ClearCache()
        Nginx ->> Bus: EnableWatchersTopic
        Bus ->> Watch: Resume watchers
        Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_OK)
        Bus ->> Cmd: Send response to management server
    else Early error (before writing files)
        Nginx ->> Files: ClearCache()
        Nginx ->> Bus: EnableWatchersTopic
        Bus ->> Watch: Resume watchers
        Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_FAILURE)
        Bus ->> Cmd: Send response to management server
    else File write error (rollback required)
        Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_ERROR)
        Bus ->> Cmd: Send error status
        Nginx ->> Files: Rollback(instanceID)
        Nginx ->> Files: ClearCache()
        Nginx ->> Bus: EnableWatchersTopic
        Bus ->> Watch: Resume watchers
        Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_FAILURE)
        Bus ->> Cmd: Send failure status
    else Files written cleanly
        Nginx ->>+ Svc: ApplyConfig(instanceID)
        Svc ->> Svc: Parse config for error log paths
        Svc ->> Svc: Validate with nginx -t
        Svc ->> Svc: Reload NGINX, wait for workers, tail error logs
        Svc -->>- Nginx: configContext, error

        alt Reload succeeded
            Nginx ->> Files: UpdateCurrentFilesOnDisk(referenced=true)
            Nginx ->> Files: ClearCache()
            Nginx ->> Bus: EnableWatchersTopic (with configContext)
            Bus ->> Watch: Resume watchers & update cached context
            Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_OK)
            Bus ->> Cmd: Send success status
        else Validation, reload, or log check failed
            Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_ERROR)
            Bus ->> Cmd: Send error status
            Note over Nginx,Svc: Continues in Config Apply Rollback flow
        end
    end
```

## Related docs

- [Config Apply Rollback](config_apply_rollback.md)
- [Config Apply States](config_apply_state.md)
