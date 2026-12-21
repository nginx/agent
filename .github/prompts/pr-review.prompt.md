---
description: 'Review the diff between the current branch and its base as if it were a pull request.'
---

# PR Review

Load and follow [`nginx-agent-code-review`](../skills/nginx-agent-code-review/SKILL.md).

1. Resolve base and head:
   - Check for stacked PRs (`gh pr view --json baseRefName,headRefName`). If `baseRefName` is not `main` (or `release-*`) and unspecified, ask whether to review **this PR** (`origin/<baseRefName>...<headRefName>`) or the **full stack** (`origin/main...<headRefName>`).
   - Default base: `origin/<baseRefName>` or `origin/main` (`origin/release-*` on release branches). Default head: `HEAD`.
2. Read the diff (`gh pr diff` or `git diff <base>...HEAD`) plus full surrounding functions and callers, then run the `nginx-agent-code-review` workflow, completeness gate, and output format.
