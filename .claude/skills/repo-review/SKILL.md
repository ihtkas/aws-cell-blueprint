---
name: repo-review
description: Review this repo's changes against its code rules (minimal code, minimal comments, no unagreed fallbacks, no silent failures, no redundant tests, Bash only for wiring) before handing them to the owner. Use before every commit or hand-off.
---

# Repo review

The owner reviews every non-test change. This review makes sure that review
only meets code that earns its place.

## Scope

Review the working tree against `HEAD` (staged, unstaged and untracked), or
the range you're given. Read every changed file in full, not only the diff
hunks.

## Checks

For each non-test file:

1. **Needed.** Every function, option, variable, output and file is used by
   something that exists now. Flag anything there for later.
2. **Comments.** Each comment explains a reason the code can't show. Flag
   comments that restate the code, section banners that add nothing, and
   stale comments.
3. **Fallbacks.** Flag retries, defaults that hide missing input, catch-all
   branches and workarounds. Each must carry a one-line reason and have been
   agreed with the owner. If you can't tell whether it was agreed, flag it.
4. **Failure.** Every error is returned, checked or exits non-zero. Flag
   ignored errors, `|| true`, `2>/dev/null` that hides a failure,
   `_ = err`, and empty catch blocks.
5. **Language fit.** Bash is wiring only, with `set -euo pipefail`. Flag
   parsing, branching logic or data handling in Bash: it belongs in Go. Flag
   any language outside Terraform, Go and Bash.
6. **Pinned.** Images, providers and tools have exact versions.
7. **Public hygiene.** Run the private-name scan in `HANDOFF.local.md`, and
   confirm that file isn't staged.

For test files:

8. **Redundant tests.** Flag tests that repeat another test's case, test a
   library, the language or AWS itself, or assert only what the compiler
   already checks.

## Report

List the findings as `path:line — rule — what to change`, most important
first. If nothing is wrong, say so in one line. Don't fix anything unless
you're asked to.
