# aws-cell-blueprint

A public, org-neutral blueprint for one secure, audit-ready AWS cell. Design
and open decisions: `docs/base-setup.md`, `docs/services.md`, `docs/ci-cd.md`,
`docs/security.md`. The code follows the layout and names in `docs/build.md`;
build nothing beyond what those docs describe without agreement.

## Stack

- Terraform for infrastructure, pinned in `mise.toml` (`mise install`).
- Go for all logic: services, ops jobs, tools, tests.
- Bash only to wire commands together: `set -euo pipefail`, no branching
  logic beyond a guard or a simple loop. Anything more belongs in Go.
- No other languages without agreement.

## Code rules

The owner reviews every non-test change, so:

- Write only what is needed now. No speculative options or layers.
- Comment only when the reason isn't obvious from the code.
- No fallbacks, retries or workarounds unless there's a strong reason and the
  owner has agreed. Each one that is agreed gets a one-line reason.
- Never fail silently. Errors are returned or exit non-zero. No ignored
  errors, no `|| true`, no empty catch.
- Tests: one per behavior that matters. Don't test the language, libraries or
  AWS itself, and don't repeat a case another test already covers.
- Pin versions: images, providers, tools.

Run the `repo-review` skill on your changes before handing them over.

## Public repo hygiene

Before every commit, run the private-name scan in `HANDOFF.local.md`. That
file is local only and must never be committed.
