# Config Apply States

During a [config apply](config_apply.md), NGINX Agent sends one or more `DataPlaneResponse` messages back to the management server so it can track progress and see the exact failure reason.

## What each status means

| Status | Where it lives | Meaning |
| --- | --- | --- |
| `COMMAND_STATUS_IN_PROGRESS` | Internal to the agent | Work is underway (applying config or rolling back). Not sent as a final result. |
| `COMMAND_STATUS_OK` | Sent to management server | Config apply succeeded (or no files needed to change). |
| `COMMAND_STATUS_ERROR` | Sent to management server | A step failed and the agent is reporting the specific error before finishing (for example, apply failed and rollback is starting, or rollback itself failed). |
| `COMMAND_STATUS_FAILURE` | Sent to management server | Final result: the requested config apply did not succeed. The message states whether rollback succeeded or failed. |

## Possible status sequences

```mermaid
flowchart TB
    subgraph S1["1. Success (or no changes)"]
        A1["Internal: IN_PROGRESS"] --> A2["Response: COMMAND_STATUS_OK"]
    end

    subgraph S2["2. Failed before writing files"]
        B1["Internal: IN_PROGRESS"] --> B2["Response: COMMAND_STATUS_FAILURE"]
    end

    subgraph S3["3. Apply failed, rollback succeeded"]
        C1["Internal: IN_PROGRESS"] --> C2["Response: COMMAND_STATUS_ERROR<br/>(apply failed, rolling back)"]
        C2 --> C3["Internal: IN_PROGRESS<br/>(rolling back)"]
        C3 --> C4["Response: COMMAND_STATUS_FAILURE<br/>(rollback successful)"]
    end

    subgraph S4["4. Apply failed, rollback also failed"]
        D1["Internal: IN_PROGRESS"] --> D2["Response: COMMAND_STATUS_ERROR<br/>(apply failed, rolling back)"]
        D2 --> D3["Internal: IN_PROGRESS<br/>(rolling back)"]
        D3 --> D4["Response: COMMAND_STATUS_ERROR<br/>(rollback failed)"]
        D4 --> D5["Response: COMMAND_STATUS_FAILURE<br/>(apply & rollback failed)"]
    end
```

> Note: When a file-write error triggers rollback (before NGINX validation/reload) and restoring files fails, the agent skips the second `COMMAND_STATUS_ERROR` and sends `COMMAND_STATUS_FAILURE` directly with both errors combined.
