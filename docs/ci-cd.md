# CI/CD

> **Status: draft.** Builds on the [base setup](base-setup.md). Guardrails are
> in [Security](security.md).

How code and one-off jobs reach the cell, and how that automation is tested.

## Requirements

| # | Requirement | Recommendation | Phase |
|---|---|---|---|
| R4 | CI reaches AWS without stored keys | GitHub OIDC to IAM roles scoped to repo + environment | 0 |
| R5 | Prod changes need an approver who is not the requester | Non-author code-owner review before merging to main, with prod environments locked to main (GitHub Team) | 0 |
| R6 | Build once, deploy the same image everywhere | One image for staging and prod, told apart by `APP_ENV`; immutable tags, scan before push, deploy by digest, ECS rollback on failure; only `main` can write to the prod repository | 0 |
| R7 | Ad hoc scripts and backfills run reviewed, least-privilege, logged | Separate ECS task definition and IAM role, launched by run-task from a reviewed workflow that someone runs by hand | 0 |
| R8 | Recurring jobs | A GitHub scheduled workflow per job, running the same ops task; EventBridge Scheduler later | 0 |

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
| `gha-build-push` | Staging | staging (any branch), production (main only) | `ecr:GetAuthorizationToken`; push actions on the staging repository only |
| `gha-push-prod` | Prod | production (main only) | The same, on the prod repository only |
| `gha-deploy-staging` | Staging | staging (any branch) | `ecr:DescribeImages`; `ecs:RegisterTaskDefinition`; `UpdateService` and `DescribeServices` on the two services; `RunTask` and `DescribeTasks` on the `migrate` family; `iam:PassRole` on the task and execution roles of every family, with `iam:PassedToService` = `ecs-tasks.amazonaws.com` |
| `gha-deploy-prod` | Prod | production (main only) | The same as staging, scoped to prod |
| `gha-ops-staging` | Staging | staging-ops | Same rights as `gha-ops-prod`, scoped to the staging cluster |
| `gha-ops-prod` | Prod | prod-ops (main only) | `ecs:RunTask` on the ops task definition family, limited to the prod cluster; `ecs:TagResource` with `ecs:CreateAction` = `RunTask`, because RunTask with tags needs it; `DescribeTasks`; PassRole on the ops roles. The workflow prints where the task logs are; reading them needs SSO |
| `gha-plan-staging` / `gha-plan-prod` | Each | staging-plan / prod-plan | `ReadOnlyAccess` and read on the state bucket, for the daily drift check. The plan output stays out of the log; reading it needs SSO |
| `gha-tf-apply` | Each | infra | Apply rights. Phase 1, when Terraform applies only from CI |

PassRole is the sensitive right. A role that can register task definitions can
run any image with the task role's permissions. Scope PassRole to named roles
and keep the `production` environment locked to `main`.

Each service has its own repository and image, and the workflows below take
a service name; see [Services and modules](services.md#images-and-deploys).
One image per service runs in both environments. The task definition sets `APP_ENV` to
`staging` or `prod`, and the app picks its config from it, so nothing
environment-specific is built into the image. Staging may run an image built
from any branch. Prod runs only images built from `main`, because only a
`main` job can push to the prod repository. A prod deploy doesn't wait for a
staging deploy.

Terraform creates the services, but CI owns the task definitions: it
registers each revision from templates in the repo, for example
`services/orders/taskdefs/orders.json`, filling in the image digest and
`APP_ENV`. Each service's desired count sits in its `service.json` beside
them, so it is reviewed like code and set by the same `UpdateService` call.

Build and deploy are separate workflows, and either can run by hand
(`workflow_dispatch`) or on a trigger:

- **Build and push** takes a branch and produces an image. Not every commit
  needs one: branches build when someone runs it, and `main` builds on push
  or by hand, as the team prefers.
- **Deploy** takes an existing image tag and an environment. It can also be
  called at the end of a build, to deploy what was just built.

So a team can build without deploying, deploy an image built earlier, or do
both in one run. The steps below are the same whichever way they start.

![CI/CD: a build feeds the staging deploy and, for main builds only, the prod
deploy; ops jobs run in staging or prod](diagrams/ci-cd.svg)

Steps:

1. Pull request: build and test with no AWS access.
2. Build, scan and push, once for ARM64 on a GitHub-hosted ARM64 runner,
   tagged `sha-<commit>`:
   - Trivy, pinned by digest, scans the built image before the push and
     fails the job on any critical finding. ECR basic scanning can't read
     distroless images, so ECR doesn't scan. The build workflow is the only
     check: a branch run can change it and push an unscanned image, but only
     to staging, since only `main` builds reach the prod repository.
   - A branch build runs in `staging` and pushes to the staging repository.
   - A `main` build runs in `production` and pushes the same image to both
     the staging and prod repositories, using `gha-build-push` and
     `gha-push-prod`.
   - Tags are immutable. A branch run could take a tag before `main` builds
     that commit; `main`'s push to staging then fails loudly, and prod is
     unaffected.
3. Deploy, to staging (any image in the staging repository) or to prod (any
   image in the prod repository, so `main` builds only; the workflow must run
   from `main`). Each deploy:
   1. registers new revisions of the service's families (the service, its
      ops jobs, and `migrate` if it has a database) with the image digest,
   2. runs the `migrate` task and fails unless it exits 0,
   3. updates the image's service, with the deployment circuit breaker set
      to roll back,
   4. polls each service's new deployment until its `rolloutState` is
      `COMPLETED`, and fails on `FAILED`. The `services-stable` waiter isn't
      enough: after a rollback the service is stable again on the old
      revision, so the waiter would pass. It also gives up after 10 minutes.
4. A rollback is a deploy of an earlier tag, or a revert PR.

Prod deploys may pick any tag in the prod repository, so a rollback is one
deploy of an earlier tag. The cost: anyone with write access can put an
earlier `main` image back on prod without a new review. Every such image was
reviewed code, and the deploy run records who chose which tag. An old image
can bring back a bug or vulnerability that a later commit fixed, so a fix for
a vulnerability should also expire the affected tags in the prod repository.

Stricter options, if this turns out too loose: refuse any tag but the current
`main` HEAD's, making a rollback a revert PR; require approval on each run
with Enterprise Cloud; or deploy from a deploy file merged to `main`.

Workflow hygiene, all Phase 0:

- `id-token: write` only on the jobs that assume a role; the default GitHub token
  read-only.
- Third-party actions pinned to a commit SHA, kept current by Dependabot,
  which also bumps the Terraform providers (see
  [base setup](base-setup.md#terraform-providers)). The Trivy image is
  pinned by digest in the build workflow and bumped by hand.
- CODEOWNERS on every path. A main-branch ruleset
  requires one approval and approval of the latest push, with no bypass.
- No `pull_request_target` workflows.
- Keep the audit record in AWS, not only in GitHub. Task logs and Postgres
  logs stay 180 days in CloudWatch. CloudTrail shows each role assumption and
  API call, but its event history keeps 90 days; 180 days needs the
  organization trail, an enhancement in
  [Security](security.md#account-guardrails). Set GitHub's run log retention
  to the repo maximum as a convenience.

### Prod approval on GitHub Team

GitHub's documentation says that on the Free, Pro and Team plans, required
reviewers and wait timers on environments work only for public repositories.
Deployment branch policies do work on Team for private repos.

| Plan | Price per user per month | How approver ≠ requester is enforced | Also gives |
|---|---|---|---|
| Team | $4 | The PR review is the approval: main needs a non-author code-owner approval, and only `main` can deploy to prod. Which `main` image to deploy, and ops jobs' run-time inputs, are not reviewed | Branch policies on environments |
| Enterprise Cloud | $21 | Required reviewers on the production and prod-ops environments, with prevent self-review, plus the PR review | SAML SSO for GitHub and the audit log API |

This design assumes GitHub Team. The prod approval for deploys is a
non-author code-owner approval on the PR, followed by the merge to main. Only
`main` can use the `production` and `prod-ops` environments, so no unreviewed
code reaches prod. Which reviewed image runs is chosen at deploy time (see
above). For ops jobs this covers the job and its workflow, not the
inputs typed when it is run (see below). Upgrade to Enterprise Cloud later, when a regulated
partner asks for SAML SSO or a separate approval click right before each prod
run.

## R7 and R8: ad hoc jobs, backfills and data fixes

Run every ad hoc job as a one-off Fargate task, from the same image and digest
as the services. Jobs get their own task definition, IAM role and database
secret. The image has no shell, so only reviewed, built code can run. Each
job has its own workflow, run by hand.

Flow:

1. The engineer adds the job and a workflow such as
   `.github/workflows/ops-backfill-orders.yml`. It triggers only on
   `workflow_dispatch`, with typed inputs: the environment (`staging` or
   `prod`) and the job's own parameters, using `choice`, `number` or
   `boolean` where possible.
2. The PR needs approval from an ops approver who is not the author
   (CODEOWNERS). CI runs the tests.
3. Someone runs the workflow from the Actions tab or with `gh workflow run`,
   filling in the inputs. A prod run must start from `main`. The job runs in
   `staging-ops` with `gha-ops-staging`, or in `prod-ops` (main only) with
   `gha-ops-prod`.
4. The workflow calls `aws ecs run-task` with:
   - the ops task definition,
   - private subnets and no public IP,
   - a command override built from the inputs, as a JSON array,
   - `startedBy` set to the GitHub run ID,
   - tags for the commit, the person who ran it and the image digest.
5. The workflow polls `describe-tasks` until the task stops, and fails if the
   exit code isn't 0. The CLI's built-in waiter gives up after about 10 minutes,
   so long jobs need a polling loop.

Inputs reach the job like this: the workflow hands them to a small Go step as
environment variables, which builds the `--overrides` JSON. They are never
written into a `run:` script with `${{ inputs.* }}`, which would let an input
inject shell commands. ECS starts the `ops` binary with those arguments, and the
binary checks them again. ECS caps the override at 8,192 characters; larger
inputs go to S3 and the job reads them from there.

What this leaves open on GitHub Team, with no other restriction:

- Anyone with write access can run a prod ops workflow with any inputs. The job
  and its inputs' types were reviewed, but the values weren't. Keep inputs
  narrow, and have the job refuse values outside the expected range. The
  options below close this.
- GitHub's "Re-run jobs" runs it again with the same inputs, so a job must be
  safe to run twice.

Ways to restrict who runs prod jobs, and with what values:

| Option | How it works | Plan | Trade-off |
|---|---|---|---|
| 1. Approval on each run | The `prod-ops` environment has required reviewers with "Prevent self-review". A dispatched run waits until someone other than the person who ran it approves, seeing the inputs | Enterprise Cloud for a private repo; required reviewers in private repos need it | Each run and its values are approved right before it starts. Costs $21 rather than $4 per user per month |
| 2. Run file merged to main | The PR adds a run file, such as `ops/runs/prod/2026-12-12-backfill-x.yaml`, holding the command and arguments. A push to `main` on that path triggers the run. The prod ops workflow has no `workflow_dispatch` trigger | Team | The values are reviewed like code. CODEOWNERS and rulesets can name different approvers per path, for example per team or per job. Slower: every run is a PR |
| 3. Separate prod ops repo | Prod ops workflows live in their own repo with a small set of people who have write access. `gha-ops-prod` trusts only that repo's `sub`. The job code stays in the app image, run by digest | Team | Limits who can run, but whoever can run still picks the values alone, unless that repo also uses option 1 or 2. Less flexible: a second repo to keep in step with the image and its jobs |

Options 2 and 3 work on GitHub Team; option 1 needs Enterprise Cloud. The blueprint
doesn't pick one: each team chooses for prod, by its plan and how much review
it wants on each run. Staging runs can stay as plain manual runs.

Credentials and access:

- The job reads its database secret from Secrets Manager with its task role
  at start. GitHub never sees it.
- ECS Exec stays off in prod, so there is no interactive path around this flow.

Each run leaves this audit trail:

- the PR and approval for the job and its workflow,
- the workflow run, with who ran it and the inputs,
- CloudTrail's `RunTask` event with its tags, for 90 days until the
  organization trail is on,
- the task's logs in CloudWatch,
- Postgres connection logs, exported to CloudWatch.

Schema migrations run as a one-off task in every deploy, before the service
update.

### Recurring jobs

A recurring job is an ops workflow with a `schedule` trigger, such as
`cron: "17 2 * * *"`, beside or instead of `workflow_dispatch`. It runs the
same steps as a manual run, in the same `staging-ops` or `prod-ops`
environment and role. The schedule and the job's fixed arguments live in the
workflow file, so both are reviewed like code.

What to accept with it:

- **Timing isn't guaranteed.** GitHub starts scheduled runs late under load,
  worst at the top of the hour, and may drop a run entirely. Pick odd minutes
  such as `:17`, and use it only for jobs where a late or skipped run is
  harmless, such as cleanups, reports and re-syncs that catch up on the next
  run.
- **Shortest interval is 5 minutes.**
- **It runs the latest `main`**, which suits the main-only `prod-ops`
  environment.
- **No person starts it.** The job and its schedule were reviewed, but each
  run happens on its own. It must be safe to run twice, and alarms on its
  failures matter more than for manual runs.
- **Runner minutes** are spent while the workflow waits for the task to
  finish.
- **In a public repo**, GitHub turns schedules off after 60 days without repo
  activity.

**Enhancement later: EventBridge Scheduler.** An AWS schedule per job calls
`RunTask` on time, with retries and no runner minutes, through a Scheduler
role with `ecs:RunTask` on the ops families and `iam:PassRole` on their roles.
Move a job there when it must run on time or must not be skipped, such as an
ERP pull with a deadline. Use Step Functions only when a job has several
steps with retries or fan-out.

## Testing the automation

Which automation gets built is still open. This section says how any of it
would be checked. The goal is to check that our automation does what we
intend, not that AWS works.

| Layer | Checks | Doesn't check |
|---|---|---|
| AWS Emulator, local, no AWS account | Terraform apply, re-plan with no changes, settings read back, drift caught, destroy. ECS `run-task` with a real container, exit code and logs | IAM decisions, cross-account or cross-region steps |
| Go tests on `terraform show -json` | Policy content: exact OIDC `sub`, PassRole scope, retention values | Behavior at run time |
| AWS sandbox account | SCPs, deploy rollback, DNS Firewall blocking, hardening at run time | — |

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
