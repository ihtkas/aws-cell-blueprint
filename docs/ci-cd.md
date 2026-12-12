# CI/CD

> **Status: draft.** Builds on the [base setup](base-setup.md). Guardrails are
> in [Security](security.md).

How code and one-off jobs reach the cell, and how that automation is tested.

## Requirements

| # | Requirement | Recommendation | Phase |
|---|---|---|---|
| R4 | CI reaches AWS without stored keys | GitHub OIDC to IAM roles scoped to repo + environment | 0 |
| R5 | Prod changes need an approver who is not the requester | Non-author code-owner review before merging to main, with prod environments locked to main (GitHub Team) | 0 |
| R6 | Build once, deploy the same image everywhere | One image for staging and prod, told apart by `APP_ENV`; immutable tags, scan on push, deploy by digest, ECS rollback on failure; prod runs only images built from main | 0 |
| R7 | Ad hoc scripts and backfills run reviewed, least-privilege, logged | Separate ECS task definition and IAM role, launched by run-task from a merged run file | 0 |
| R8 | Recurring jobs | EventBridge Scheduler to the same ops task definition | 0 or later |

## R4 to R6: deploys from GitHub-hosted runners

Use GitHub's OIDC token to assume an IAM role per job, with no AWS keys stored
anywhere. Each AWS role belongs to one GitHub environment, and the role ARN
sits there as an environment variable rather than a secret. It doesn't need to be secret,
because the role's trust policy does the locking.

How the lock works:

- Each IAM role trusts GitHub's OIDC provider with `aud` = `sts.amazonaws.com`
  and an exact `sub` match on one repo and one environment, for example
  `repo:<org>/<repo>:environment:production`. No wildcards.
- The `production` and `prod-ops` environments' deployment branch policy
  allows `main` only. That setting works on GitHub Team for private repos, so
  a workflow on any other branch cannot get a prod token. The `staging`
  environment allows any branch.
- Opt the org into GitHub's immutable subject claims now. The `sub` then carries
  owner and repo IDs (`repo:<org>@<id>/<repo>@<id>:...`), so a deleted and
  re-registered repo name can't mint a matching token. Repos created after
  15 July 2026 use this format automatically, so trust policies must match it.
- Phase 1 option: a custom `sub` template that also includes `job_workflow_ref`,
  so only one named deploy workflow file can assume the prod role.

```json
{
  "Effect": "Allow",
  "Principal": { "Federated": "arn:aws:iam::<prod-account>:oidc-provider/token.actions.githubusercontent.com" },
  "Action": "sts:AssumeRoleWithWebIdentity",
  "Condition": {
    "StringEquals": {
      "token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
      "token.actions.githubusercontent.com:sub": "repo:<org>@<org-id>/<repo>@<repo-id>:environment:production"
    }
  }
}
```

| Role | Account | Trusted environment | Allowed actions |
|---|---|---|---|
| `gha-build-push` | Staging | staging (any branch) | `ecr:GetAuthorizationToken`; push actions on the app repository only |
| `gha-deploy-staging` | Staging | staging (any branch) | `ecs:RegisterTaskDefinition`, `DescribeTaskDefinition`; `UpdateService` and `DescribeServices` on the two services; `iam:PassRole` on the task and execution roles with `iam:PassedToService` = `ecs-tasks.amazonaws.com` |
| `gha-deploy-prod` | Prod | production (main only) | Pull from the staging repository, push to the prod repository, then the same ECS and PassRole rights as staging, scoped to prod |
| `gha-ops-staging` | Staging | staging-ops | Same rights as `gha-ops-prod`, scoped to the staging cluster |
| `gha-ops-prod` | Prod | prod-ops (main only) | `ecs:RunTask` on the ops task definition family, limited to the prod cluster; `ecs:TagResource` with `ecs:CreateAction` = `RunTask`, because RunTask with tags needs it; `DescribeTasks`; PassRole on the ops roles; read the ops log group |
| `gha-tf-plan` / `gha-tf-apply` | Each | pull request / infra | Read-only plus state read for plan; apply rights for apply. Phase 1, when Terraform applies only from CI |

PassRole is the sensitive right. A role that can register task definitions can
run any image with the task role's permissions. Scope PassRole to named roles
and keep the `production` environment locked to `main`.

One image runs in both environments. The task definition sets `APP_ENV` to
`staging` or `prod`, and the app picks its config from it, so nothing
environment-specific is built into the image. Staging may run an image built
from any branch; prod runs only images built from `main`. A prod deploy
doesn't wait for a staging deploy.

Pipeline:

1. Pull request: build and test with no AWS access.
2. Build and push: build once for ARM64 on a GitHub-hosted ARM64 runner and
   push `sha-<commit>` to the staging ECR repository, from any branch. Tags
   are immutable, images are scanned on push, and the job fails on critical
   findings.
3. Deploy staging: any pushed image, by digest. ECS waits for a stable
   service, and the deployment circuit breaker is set to roll back.
4. Deploy prod, from `main` only: the job first fails unless its commit is the
   current `main` HEAD. Otherwise "Re-run jobs" on an old run would put an
   older image back on prod with no review. It then copies that commit's
   digest into the prod ECR repository and updates the service by digest.
   Prod pulls only from its own account, so the cell stays self-contained. A
   rollback is a revert PR.

Workflow hygiene, all Phase 0:

- `id-token: write` only on the jobs that assume a role; the default GitHub token
  read-only.
- Third-party actions pinned to a commit SHA, kept current by Dependabot.
- CODEOWNERS on `.github/workflows/`, `infra/` and `ops/`. A main-branch ruleset
  requires one approval and approval of the latest push, with no bypass.
- No `pull_request_target` workflows.
- Keep the 180-day audit record in AWS, not only in GitHub. CloudTrail shows each
  role assumption and API call, and ECS task logs land in CloudWatch. Set
  GitHub's run log retention to the repo maximum as a convenience.

### Prod approval on GitHub Team

GitHub's documentation says that on the Free, Pro and Team plans, required
reviewers and wait timers on environments work only for public repositories.
Deployment branch policies do work on Team for private repos.

| Plan | Price per user per month | How approver ≠ requester is enforced | Also gives |
|---|---|---|---|
| Team | $4 | The PR review is the approval: main needs a non-author code-owner approval, and merging triggers the deploy or job | Branch policies on environments |
| Enterprise Cloud | $21 | Required reviewers on the production and prod-ops environments, with prevent self-review, plus the PR review | SAML SSO for GitHub and the audit log API |

This design assumes GitHub Team. The prod approval for deploys and ops runs is a
non-author code-owner approval on the PR, followed by the merge to main. Only
`main` can use the `production` and `prod-ops` environments, so nothing reaches
prod without that review. Upgrade to Enterprise Cloud later, when a regulated
partner asks for SAML SSO or a separate approval click right before each prod
run.

## R7 and R8: ad hoc jobs, backfills and data fixes

Run every ad hoc job as a one-off Fargate task, from the same image and digest
as the services. Jobs get their own task definition, IAM role and database
secret. The image has no shell, so only reviewed, built code can run. A run
file, reviewed like code, names the command to run.

Flow:

1. The engineer adds the job and a run file such as
   `ops/runs/2026-12-12-backfill-x.yaml`, which holds the target environment
   (`staging` or `prod`), the command and its arguments.
2. The PR needs approval from an ops approver who is not the author
   (CODEOWNERS). CI runs the tests.
3. Merging triggers the ops workflow on that path. It runs in `staging-ops`
   with `gha-ops-staging`, or in `prod-ops` (main only) with `gha-ops-prod`,
   as the run file says.
4. The workflow calls `aws ecs run-task` with:
   - the ops task definition,
   - private subnets and no public IP,
   - the command from the run file,
   - `startedBy` set to the GitHub run ID,
   - tags for the PR, commit and image digest.
5. The workflow polls `describe-tasks` until the task stops, and fails if the
   exit code isn't 0. The CLI's built-in waiter gives up after about 10 minutes,
   so long jobs need a polling loop.

GitHub's "Re-run jobs" starts a merged workflow again with no new review, so a
job must be safe to run twice.

Credentials and access:

- ECS injects the job's database secret from Secrets Manager into the task at
  start. GitHub never sees it.
- ECS Exec stays off in prod, so there is no interactive path around this flow.

Each run leaves this audit trail:

- the PR and its approval,
- the workflow run,
- CloudTrail's `RunTask` event with its tags,
- the task's logs in CloudWatch,
- Postgres connection logs.

Recurring jobs use EventBridge Scheduler targeting the same ops task definition.
Use Step Functions only when a job has several steps with retries or fan-out.
Avoid GitHub cron for prod jobs: its timing isn't guaranteed, and it gives CI
standing prod access. Schema migrations can use the same one-off task pattern as
a deploy step before the service update.

## Testing the automation

Which automation gets built is still open. This section says how any of it
would be checked. The goal is to check that our automation does what we
intend, not that AWS works.

| Layer | Checks | Doesn't check |
|---|---|---|
| AWS Emulator, local, no AWS account | Terraform apply, re-plan with no changes, settings read back, drift caught, destroy. ECS `run-task` with a real container, exit code and logs | IAM decisions, cross-account or cross-region steps |
| Go tests on `terraform show -json` | Policy content: exact OIDC `sub`, PassRole scope, retention values | Behavior at run time |
| AWS sandbox account | SCPs, cross-account copies, deploy rollback, DNS Firewall blocking, hardening at run time | — |

### AWS Emulator results

From a spike against release 1.0.1207 (12 Dec 2026), in
[`spikes/aws-emulator`](../spikes/aws-emulator). It covers one account with 53
resources: VPC, zonal NAT, S3 endpoint, security groups, flow logs, DNS
Firewall, KMS, ECR, ECS ops task, Secrets Manager, Scheduler and the GitHub
OIDC role.

What worked:

- Apply, a clean re-plan, and destroy.
- Settings read back as written: ECR tags immutable, scan on push, KMS;
  180-day log retention; flow logs active; DNS Firewall rules associated with
  the VPC.
- An out-of-band change (ECR set to mutable) showed up in the plan, and apply
  reverted it.
- `run-task` ran the container. The task stopped with
  `EssentialContainerExited`, the container's exit code, its image digest, and
  logs in CloudWatch. The secret was injected and the container ran as the
  user from the task definition. An image that was never pushed stopped with
  `TaskFailedToStart`.
- ECR refused to point an immutable tag at a different image.

Limits, and what the spike does about them:

- **S3 buckets.** AWS provider v6 reads bucket tags through S3 Control. The
  SDK puts the account ID in that host name, so the request never reaches the
  emulator. On the emulator, `manage_s3_buckets = false`.
- **A DNS Firewall domain of `*`.** The emulator refuses it; AWS accepts it.
  On the emulator, `dns_block_all_domain` is a stand-in.
- **Domains come back with a trailing dot.** Write them with the dot, or every
  plan shows a change.
- **Image push.** The registry endpoint can't take a chunked blob upload, so
  `push-via-ecr-api.sh` uses ECR's layer-upload API.
- **Not enforced:** `readonlyRootFilesystem`, IAM decisions the way AWS makes
  them, and anything across accounts or regions. An open emulator issue says
  the ECS deployment circuit breaker never rolls back. The spike didn't test
  rollback.

To run it (needs Docker and Apple silicon; Terraform comes from `mise.toml`):

```bash
mise install
E=spikes/aws-emulator/emu.sh
$E start
$E tf init
$E tf apply -var-file=emulator.tfvars
$E push-ops-image cell-spike/app probe-1
$E tf plan -detailed-exitcode -var-file=emulator.tfvars
$E stop
```

## Sources

- GitHub OIDC token claims
- Immutable subject claims for GitHub Actions OIDC tokens
- GitHub deployments and environments
- GitHub pricing
- Amazon ECR exceptions to tag immutability
