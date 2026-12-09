# Config Apply Rollback

If a [config apply](config_apply.md) fails after files have already been modified, NGINX Agent restores the previous configuration so NGINX stays in a working state.

There are two rollback paths depending on how far the apply got:

1. **File-write rollback** - Writing files or updating `manifest.json` failed before NGINX was touched. The agent restores files from backup and finishes without reloading NGINX.
2. **Full rollback** - Files were written, but `nginx -t`, the NGINX reload, or post-reload error log checks failed. The agent restores files from backup **and** re-runs validation and reload on the restored config.

## Full rollback sequence

```mermaid
sequenceDiagram
    participant Cmd as Command Plugin
    participant Bus as Message Bus
    participant Watch as Watcher Plugin
    participant Nginx as NGINX Plugin
    participant Files as File Manager Service
    participant Svc as NGINX Service

    Note over Nginx: ApplyConfig returned an error and<br/>COMMAND_STATUS_ERROR was already sent

    Nginx ->>+ Files: Rollback(instanceID)
    Files ->> Files: Delete newly added files
    Files ->> Files: Move backup files back into place
    Files ->> Files: Restore previous manifest.json
    Files -->>- Nginx: rollbackErr

    alt File restore failed
        Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_ERROR: Rollback failed)
        Bus ->> Cmd: Send rollback error
        Nginx ->> Files: ClearCache()
        Nginx ->> Bus: EnableWatchersTopic
        Bus ->> Watch: Resume watchers
        Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_FAILURE: apply & rollback failed)
        Bus ->> Cmd: Send final failure
    else File restore succeeded
        Nginx ->>+ Svc: ApplyConfig(instanceID)
        Svc ->> Svc: Validate restored config (nginx -t)
        Svc ->> Svc: Reload NGINX & monitor error logs
        Svc -->>- Nginx: reloadErr

        alt Restored config reloaded cleanly
            Nginx ->> Files: ClearCache()
            Nginx ->> Bus: EnableWatchersTopic
            Bus ->> Watch: Resume watchers
            Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_FAILURE: rollback successful)
            Bus ->> Cmd: Send final failure
        else Restored config failed to reload
            Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_ERROR: Rollback failed)
            Bus ->> Cmd: Send rollback error
            Nginx ->> Files: ClearCache()
            Nginx ->> Bus: EnableWatchersTopic
            Bus ->> Watch: Resume watchers
            Nginx ->> Bus: DataPlaneResponseTopic (COMMAND_STATUS_FAILURE: apply & rollback failed)
            Bus ->> Cmd: Send final failure
        end
    end
```

## Related docs

- [Config Apply](config_apply.md)
- [Config Apply States](config_apply_state.md)
