---
name: nginx-agent-code-review
description: 'Workflow, verification gates, severity ladder, and output format for reviewing NGINX Agent v3 pull requests and branches. Use when reviewing a PR locally, running the pr-review prompt, or acting as an automated PR reviewer. Delegates domain detail to nginx-agent-* skills.'
---

# NGINX Agent Code Review

This skill defines **how** to review an `nginx-agent` PR or branch: verification rules, severity classification, completeness checks, local worktree hygiene, and output format. Load the referenced `nginx-agent-*` domain skills for subsystem specifics instead of relying on memory.

## When This Skill Applies

- Local branch or PR review in IDE chat or CLI ("review my branch", "review PR #N", `/pr-review`)
- `.github/prompts/pr-review.prompt.md` invocation
- Automated GitHub pull request code review

---

## Review Guardrails

- Comment only at **>80% confidence** after verifying against surrounding code and callers.
- Be **concise, actionable, and file+line specific**. Point at the fix, not abstract theory.
- Prefer **one verified high-signal finding** over several speculative notes.
- Do **not** compliment, narrate the diff, or rewrite large code blocks for the author.
- **Never** quote secrets, tokens, private keys, or `NGINX_LICENSE_JWT` values in review output.
- Never fabricate file paths, symbol names, or line numbers.

---

## Verify Before Flagging

Speculation is not review. Confirm every claim before writing it:

| If your comment claims... | First verify by... |
| --- | --- |
| "Tool X (Renovate, golangci-lint, lefthook) doesn't check Y" | Reading `renovate.json`, `.golangci.yml`, `lefthook.yml`, or `.github/workflows/ci.yml`. |
| "This breaks callers / panics on nil" | Grepping callers across `internal/`, `cmd/`, `pkg/`, and checking protobuf getter nil-safety (`GetFoo()` handles nil receivers). |
| "Untrusted input reaches filesystem / command execution" | Tracing the actual trust boundary: `FileManagerService.checkAllowedDirectory()`, `ValidateFilePath()` (`regexInvalidPath`), and `pkg/host/exec`. |
| "Generated proto / fake / metadata file is stale or wrong" | Checking the source file (`*.proto`, `//counterfeiter:generate`, `catalog/*`) and re-running the generator in a detached worktree if needed. Comment on the source, not the generated file. |
| "NGINX directive / Plus API / OTel component behaves as Z" | Checking <https://nginx.org/en/docs/>, <https://nginx.org/en/docs/http/ngx_http_api_module.html>, or upstream OTel Collector docs and citing the page. |
| "Docs say `Resource Plugin` / `WriteConfigSuccessfulTopic` handles this" | Checking live v3 code in `internal/nginx/nginx_plugin.go` and `internal/watcher/watcher_plugin.go` (`docs/architecture/config_apply.md` has legacy names). |

If you cannot verify a claim from code, docs, or command output, drop it.

---

## Review Workflow

1. **Read intent first** -- Read PR title, description, and linked issue.
2. **Determine base and head** -- Check if the PR is part of a stack (`gh pr view` / `gh stack`). For local interactive reviews on a stack, ask whether to review this PR (`origin/<base>...<head>`) or the full stack (`origin/main...<stack-tip>`). Unattended reviews target `origin/<base>...<head>`.
3. **Inspect the diff and surrounding files** -- Read full functions and callers outside diff hunks.
4. **Classify touched areas** (table below) and load the matching `nginx-agent-*` domain skills.
5. **Walk review dimensions in order**: Security -> Public API & Compatibility -> Concurrency & Lifecycle -> Architecture & Completeness -> Tests -> Packaging & CI.
6. **Run the Completeness Gate** below.
7. **Emit output** strictly in the Output Format below.
8. **Clean up** any temporary worktree or artifacts created during local review.

### Local Checkout Safety & Cleanup

Never mutate the user's working tree during a local review (`make lint` runs `buf generate`, `make unit-test` writes `./build/`):

- If running generators or tests locally, create a detached throwaway worktree:
  `git worktree add --detach /tmp/nginx-agent-pr-<n> FETCH_HEAD` (or `HEAD`).
- Pass env vars inline per command (`GH_PAGER=cat gh pr diff <n>`); never `export` into shared state.
- Remove only the worktree and scratch files created by this review (`git worktree remove /tmp/nginx-agent-pr-<n>`) and confirm `git status --short` matches its pre-review state. Never run `go clean -cache` or `docker system prune`.

---

## Severity Ladder

Use **only** `Blocking` and `Non-blocking` -- no "nit", "minor", "FYI", or overall approve/reject stamp.

| Severity | Criteria |
| --- | --- |
| **Blocking** | Verified defect where you can name the trigger, failure, and blast radius in one sentence (security bypass, data race, goroutine leak, broken rollback/watcher re-enable, wire break in `api/grpc/mpi/v1`, stale codegen, or untested behavior change). |
| **Non-blocking** | Verified maintainability, observability, or non-security edge-case gap with no immediate runtime break. |

### Fixed Verdicts

| Situation | Verdict |
| --- | --- |
| File read/write/delete path bypasses `allowed_directories` or `ValidateFilePath()` | **Blocking** -- arbitrary filesystem access |
| `ConfigApply` error branch returns without calling `completeConfigApply()` / `EnableWatchersTopic` | **Blocking** -- leaves file and instance watchers permanently disabled |
| Auxiliary (`model.Auxiliary`) plugin allowed to mutate config, files, or Plus upstreams | **Blocking** -- violates read-only auxiliary plane isolation |
| Breaking wire change in `api/grpc/mpi/v1/*.proto` or signature break in `pkg/*` without coordination | **Blocking** -- breaks downstream consumers (NGF, NGINX One) |
| `.proto` edited without regenerated `*.pb.go`, `*.pb.validate.go`, and `docs/proto/protos.md` | **Blocking** -- `make lint` / `lefthook` fails and docs drift |
| `nginxreceiver/metadata.yaml` or `nginxplusreceiver/metadata.yaml` edited directly without updating `catalog/{nginx,nginxplus}/` | **Blocking** -- overwritten on next `make generate` |
| Mocked interface changed without regenerating `*fakes/fake_*.go` | **Blocking** -- unit tests fail to compile |
| Background goroutine spawned without cancellation / `WaitGroup` wait in `Close(ctx)` | **Blocking** -- goroutine leak (`goleak`) |
| Shared plugin state (`agentConfig`, manifest, watcher slices) accessed across `Reconfigure`/`Process` without mutex | **Blocking** -- data race under `make race-condition-test` |
| Plus repo certs (`nginx-repo.crt`/`.key`) or `NGINX_LICENSE_JWT` baked into a Docker layer (`COPY`) or logged | **Blocking** -- credential leak |
| GitHub Action unpinned (tag/branch instead of 40-char SHA) or `az-sync` missing fork/bot `if:` gate | **Blocking** -- CI supply-chain / fork failure |
| Behaviour or security validation change with no unit/negative test | **Blocking** |
| Missing `Test 1:` numbering prefix on new table-driven test cases | **Non-blocking** |
| Formatting, import grouping, or rules already enforced by `golangci-lint` | **Drop** -- CI `lint` job owns it (mention only if `lint` was clearly not run and will fail) |

---

## Completeness Gate

Check every row triggered by the diff:

| If the diff touches... | Confirm the PR also includes... |
| --- | --- |
| `api/grpc/mpi/v1/*.proto` | Regenerated `*.pb.go`, `*_grpc.pb.go`, `*.pb.validate.go`, `docs/proto/protos.md`, and `v1fakes/` (if service RPCs changed) |
| Any `//counterfeiter:generate` interface | Regenerated `*fakes/fake_*.go` |
| `catalog/{nginx,nginxplus}/*.yaml` | Regenerated receiver `metadata.yaml` and `internal/metadata/**` (`make *-metadata-gen`) |
| `certificatereceiver/metadata.yaml` or `containermetricsreceiver/**/metadata.yaml` | Regenerated `internal/metadata/**` (`go generate`) |
| `internal/config/flags.go` (new config key) | Matching entries in `defaults.go`, `types.go`, `registerFlags()` / `ResolveConfig()` in `config.go`, and `config_test.go` |
| `internal/bus/topics.go` or `Plugin.Subscriptions()` | `ServerType` filtering checked for dual-plane safety + updated `Test<Plugin>_Subscriptions` |
| `.nfpm.yaml` | Matching check on `scripts/packages/.local-nfpm.yaml` (and `scripts/selinux/` if new host paths/sockets are accessed on RPM distros) |
| `go.mod` / external imports | Clean `go.mod` and `go.sum` |

---

## Change Type Classification

| Touched Path | Review Focus | Load Skill |
| --- | --- | --- |
| `api/grpc/mpi/v1/**`, `internal/command/**`, `internal/grpc/**` | Wire compatibility, proto validation, `Command` vs `Auxiliary` isolation, mTLS/proxy handling | `nginx-agent-add-feature`, `nginx-agent-structure` |
| `internal/file/**`, `internal/nginx/**` | `allowed_directories`, `manifestLock`, `nginx -t` + reload log tailing, rollback & `EnableWatchersTopic` | `nginx-agent-structure`, `nginx-agent-debugging` |
| `internal/watcher/**`, `internal/bus/**`, `internal/plugin/**` | Concurrency, watcher pause/flush during apply, goroutine shutdown (`goleak`), `Reconfigure` rollback | `nginx-agent-structure`, `nginx-agent-add-feature` |
| `internal/collector/**`, `catalog/**`, `templates/**` | Weaver vs `mdatagen` source of truth, `factories.go`, `otelcol.tmpl` indentation, scraper cleanup | `nginx-agent-otel-metrics` |
| `internal/config/**`, `pkg/config/**`, `nginx-agent.conf` | Viper `NGINX_AGENT_*` env binding, `ValidateFilePath`, `mapper.go` parity | `nginx-agent-add-feature` |
| `**/*_test.go`, `test/**` | `Test N:` naming, `counterfeiter` fakes, race safety, `goleak`, `testcontainers` assertions | `nginx-agent-testing` |
| `Makefile*`, `.nfpm.yaml`, `scripts/**`, `.github/workflows/**` | PGO, `.nfpm.yaml` vs `.local-nfpm.yaml`, `--secret` mounts, pinned Action SHAs, `az-sync` fork gates | `nginx-agent-packaging-ci` |

---

## Output Format

Omit any section that has no items:

```markdown
### Summary

One or two sentences stating what the change does and whether any Blocking issues exist.

### Blocking

- [path/to/file.go:LN](path/to/file.go#LN) -- Trigger, failure, and blast radius. One-line fix suggestion.

### Non-blocking

- [path/to/file.go:LN](path/to/file.go#LN) -- Concise improvement suggestion.
```
