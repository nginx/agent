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

Only two severities: **Blocking** (verified bug, security/isolation bypass, race/leak, wire break, missing test, or missing generated artifact) and **Non-blocking** (verified maintainability or non-security edge-case gap).

| Check | Verdict if Violated |
| --- | --- |
| File read/write/delete bypasses `allowed_directories` or `ValidateFilePath()`, or exceeds `0600`/`0750` perms | **Blocking** |
| `ConfigApply` path returns without `completeConfigApply()` / `EnableWatchersTopic` | **Blocking** (watchers stay disabled) |
| `model.Auxiliary` plugin allowed to apply configs, update files, or run mutating Plus actions | **Blocking** |
| Uncoordinated breaking change in `api/grpc/mpi/v1/*.proto` or exported `pkg/*` API | **Blocking** |
| `.proto` changed without regenerated `*.pb*.go`, `docs/proto/protos.md`, and `v1fakes/` (if RPCs changed) | **Blocking** |
| `//counterfeiter:generate` interface changed without regenerated `*fakes/fake_*.go` | **Blocking** |
| `catalog/{nginx,nginxplus}/*.yaml` changed without `make *-metadata-gen` (or `nginx{,plus}receiver/metadata.yaml` edited directly) | **Blocking** |
| `certificate` / `containermetrics` `metadata.yaml` changed without `go generate` | **Blocking** |
| Goroutine spawned without `ctx` cancel + `WaitGroup` wait in `Close(ctx)`, or shared plugin state accessed without mutex | **Blocking** |
| `.nfpm.yaml` changed without checking `scripts/packages/.local-nfpm.yaml` (and `scripts/selinux/` on new host paths) | **Blocking** |
| Plus certs/JWT copied into Docker layer (`COPY`) or GitHub Action unpinned / missing fork+bot `if:` gate on `get-from-vault` | **Blocking** |
| Behaviour or validation change without unit/negative test, or dirty `go.mod`/`go.sum` | **Blocking** |
| New table-driven test cases missing `Test 1:` prefix | **Non-blocking** |

## Output Format (omit empty sections)

```markdown
### Summary

One or two sentences: what the change does and whether any Blocking issues exist.

### Blocking

- [path/to/file.go:LN](path/to/file.go#LN) -- Trigger, failure, blast radius. One-line fix.

### Non-blocking

- [path/to/file.go:LN](path/to/file.go#LN) -- One-line improvement.
```
