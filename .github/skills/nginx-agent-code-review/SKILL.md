---
name: nginx-agent-code-review
description: 'Workflow, verification gates, severity ladder, and output format for reviewing NGINX Agent v3 pull requests and branches. Use on PR reviews, branch diffs, or /pr-review. Delegates subsystem rules to nginx-agent-* skills.'
---

# NGINX Agent Code Review

- **>80% confidence only**: Verify every claim against full functions, callers, config files (`renovate.json`, `.golangci.yml`, `lefthook.yml`, `ci.yml`), or upstream [NGINX](https://nginx.org/en/docs/) / [Agent v3](https://docs.nginx.com/nginx-one-console/agent/) docs (cite doc URLs read). Unverified -> drop.
- **Signal**: File+line specific, one-line fix suggestion. No compliments, diff narration, rewrites, style nits owned by `golangci-lint`/`gofumpt`, or comments on generated files (comment on the generator source). Never output secrets, keys, tokens, or `NGINX_LICENSE_JWT`.
- **Detached worktree for local checks**: `make lint` runs `buf generate` and `make unit-test` writes `./build/`. Never dirty the user's checkout -- use `git worktree add --detach /tmp/nginx-agent-pr-<n> HEAD`, pass env vars inline, and `git worktree remove` when done (never run `go clean -cache` or `docker system prune`).

## Skill Routing by Diff Path

| Touched Path | Load Skill |
| --- | --- |
| `api/grpc/mpi/v1/**`, `internal/{command,grpc,file,nginx,watcher,bus,plugin}/**` | `nginx-agent-structure` (+ `nginx-agent-add-feature` for new RPCs/plugins/actions) |
| `internal/config/**`, `pkg/config/**`, `nginx-agent.conf` | `nginx-agent-add-feature` |
| `internal/collector/**`, `catalog/**`, `templates/**` | `nginx-agent-otel-metrics` |
| `**/*_test.go`, `test/**` | `nginx-agent-testing` |
| `Makefile*`, `.nfpm.yaml`, `scripts/**`, `.github/workflows/**` | `nginx-agent-packaging-ci` |

## Verdicts & Completeness Gate

Only two severities:

- **Blocking**: Any violation of the Key Invariants in `.github/copilot-instructions.md` or the routed `nginx-agent-*` skill rules (filesystem/`allowed_directories` or perm limits, `ConfigApply` missing `completeConfigApply()`, `model.Auxiliary` mutating state, uncoordinated `api/grpc/mpi/v1` or `pkg/*` wire/API break, goroutine leak or unguarded shared plugin state, `.nfpm.yaml` / `.local-nfpm.yaml` / SELinux drift, Docker layer secret `COPY`, unpinned Action or missing fork/bot `if:` gate on `get-from-vault`), missing regenerated artifacts (`*.pb*.go`, `docs/proto/protos.md`, `*fakes/`, Weaver/`mdatagen` metadata), behaviour/validation change without unit/negative test, or dirty `go.mod`/`go.sum`.
- **Non-blocking**: Verified maintainability gap, non-security edge case, new table-driven test cases missing the `Test 1:` prefix, or stale `.github/copilot-instructions.md` / `.github/skills/*/SKILL.md` after changing documented commands, paths, topics, or invariants.

## Output Format (omit empty sections)

```markdown
### Summary

One or two sentences: what the change does and whether any Blocking issues exist.

### Blocking

- [path/to/file.go:LN](path/to/file.go#LN) -- Trigger, failure, blast radius. One-line fix.

### Non-blocking

- [path/to/file.go:LN](path/to/file.go#LN) -- One-line improvement.
```
