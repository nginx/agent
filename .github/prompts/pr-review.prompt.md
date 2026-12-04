---
description: 'Review the diff between the current branch and its base as if it were a pull request.'
---

# PR Review

Load and follow the **`nginx-agent-code-review`** skill at [`.github/skills/nginx-agent-code-review/SKILL.md`](../skills/nginx-agent-code-review/SKILL.md).

## Task

1. Determine the base and head:
   - Check if the branch/PR is part of a stack using `gh` CLI (`gh pr view` or `gh stack`).
   - If part of a stack and not specified, show the stack chain and ask whether to review **this PR only** (`origin/<baseRefName>...<headRefName>`) or the **full stack** (`origin/main...<stack-tip>`).
   - Base: `origin/<baseRefName>`, falling back to `origin/main` (or `origin/release-*` when on a release branch).
   - Head: target PR head (or stack tip), falling back to `HEAD`.
2. Inspect the diff (`gh pr diff` or `git diff <base>...HEAD`) and read surrounding context in modified files.
3. Classify the change using the **Change Type Classification** table in `nginx-agent-code-review` and load the referenced `nginx-agent-*` skills.
4. Walk the review dimensions and **Completeness Gate** (Security -> Compatibility -> Concurrency -> Architecture -> Tests -> Packaging/CI).
5. Verify every finding against real code, callers, or docs. Never fabricate line numbers or symbols.
6. Output the review using the **Output Format** (`Summary` / `Blocking` / `Non-blocking`).

## Constraints

- Comment only at >80% confidence.
- Do not compliment, restate the diff, or rewrite large code sections for the author.
- Never include credentials, private keys, tokens, or license JWTs in review output.
