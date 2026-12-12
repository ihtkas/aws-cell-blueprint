# Requirements and recommendations

> **Status: draft.** Written for one concrete starting point (below) and being
> refined. Prices are Singapore (`ap-southeast-1`) list prices read from the AWS
> Price List API on 12 Dec 2026.

## Starting point

The base design this builds on:

- One cell in a single AWS region (Singapore, `ap-southeast-1`).
- Services on ECS Fargate, infrastructure in Terraform.
- CI/CD on GitHub Actions with short-lived AWS roles.
- Five accounts: management, log archive, security, staging, prod.
- Outbound traffic limited, by design, to LLM API calls, tracing, and pulls from
  partner ERP systems.

For Phase 0 this adds:

- an egress allow-list that is enforced,
- a two-person rule for deploys and prod scripts, built on GitHub Team,
- one-off jobs as their own ECS task definition,
- five small baseline gaps.

Together they cost roughly $5 to $10 a month per environment. Three decisions
remain, listed at the end.

## Requirements at a glance

| # | Requirement | Recommendation | Phase | Change to the base design |
|---|---|---|---|---|
| R1 | Apps in private subnets can reach the internet | One NAT gateway per cell now; regional NAT across both zones from Phase 0B | 0, 0B | Keep, plus a later step |
| R2 | Outbound calls go only to listed destinations | Route 53 DNS Firewall allow-list plus VPC flow logs | 0 | Add |
| R3 | Multi-account, region-locked, audit-ready AWS baseline | Keep Control Tower (landing zone v4), no Account Factory for Terraform | 0 | Keep, narrowed |
| R4 | CI reaches AWS without stored keys | GitHub OIDC to IAM roles scoped to repo + environment | 0 | Make explicit |
| R5 | Prod changes need an approver who is not the requester | Non-author code-owner review before merging to main, with deploy environments locked to main (GitHub Team) | 0 | Decided: GitHub Team |
| R6 | Build once, deploy the same image everywhere | Immutable tags, scan on push, promote by digest, ECS rollback on failure | 0 | Make explicit |
| R7 | Ad hoc scripts and backfills run reviewed, least-privilege, logged | Separate ops binary and ECS task definition, launched by run-task from a merged run file | 0 | Detail added |
| R8 | Recurring jobs | EventBridge Scheduler to the same ops task definition | 0 or later | Add |
| R9 | Load balancer reachable only through Cloudflare | Security group on Cloudflare ranges plus authenticated origin pulls | 0 | Add |
| R10 | Member accounts have no usable root credentials | Organizations centralized root access | 0 | Add |
| R11 | Terraform state is protected and auditable | Versioned, encrypted S3 state per account, written only by CI or SSO roles | 0 | Add |
| R12 | Backups survive a compromised prod account | AWS Backup vault lock plus copy to another account in the same region | 0B | Add |
| R13 | CERT-In log location matches the region guardrail | Confirm with counsel before the guardrail is final | 0 | Open question |

## R1 and R2: internet egress

Keep one zonal NAT gateway per cell for Phase 0, and add a DNS allow-list. The
base design says LLM prompts, traces and ERP pulls are the only outbound flows,
and the allow-list makes that true. A NAT gateway on its own lets any container
reach any address.

A month is 730 hours.

| Option | What it costs (ap-southeast-1) | Good for | Catch |
|---|---|---|---|
| One zonal NAT gateway (base design) | $0.059/hr + $0.059/GB, plus $0.005/hr for its public IP: about $47/month | Phase 0, matches the single-zone database | If its zone fails, the other zone loses egress too |
| Regional NAT gateway, both zones | Billed per zone it runs in: about $93/month for two zones with IPs | Phase 0B, when the database standby goes on | Automatic mode lets AWS manage the IPs; use manual mode if a partner allow-lists our IP |
| fck-nat or a NAT instance | t4g.nano class instance, a few dollars a month | Staging only, if the $47 matters | A server to patch and keep alive, which brings it into scope for host patching and hardening controls |
| Interface VPC endpoints (ECR, Logs, Secrets Manager, STS, KMS) | $0.013/hr per zone + $0.01/GB: about $19/month per endpoint across two zones | When NAT data passes about 390 GB a month per service, or a bank asks that AWS traffic never leave the VPC | Six endpoints cost about $114/month, more than the NAT saving at today's volume |
| S3 gateway endpoint (base design) | Free | Now; ECR image layers also come from S3 | None |
| Route 53 Resolver DNS Firewall | $0.60 per million queries + $0.0005 per listed domain a month: about $1/month | Phase 0 allow-list of named destinations | Stops lookups by name, not a connection to a hard-coded IP |
| AWS Network Firewall | $0.395/hr per zone endpoint + $0.065/GB: about $288/month per zone | Only when a contract requires enforced egress filtering by IP and TLS name | Expensive for Phase 0 |

- **Phase 0:** one zonal NAT gateway with its own Elastic IP, which gives partners
  a stable address. Add the free S3 endpoint, and set DNS Firewall to block
  everything except an allow-list: the LLM API, the tracing endpoint, partner
  ERPs and AWS service names. Send VPC flow logs to the log archive for 180 days.
- **Phase 0B:** switch to a regional NAT gateway in both zones when the database
  standby goes on, so one zone can fail without cutting LLM and ERP calls.
- **Later:** add interface endpoints when CloudWatch shows NAT data past the
  break-even. Add Network Firewall only if a bank's contract asks for it.

## R3: AWS accounts, Control Tower or plain Organizations

The base design uses Control Tower because it is the managed way to stand up the
five accounts. It also sets up an organization CloudTrail, the
Singapore-only region control and Identity Center. Control Tower itself costs
nothing; you pay for the CloudTrail, Config and Service Catalog it turns on.
Landing zone v4 makes Config, CloudTrail and the log archive optional
integrations, so it is lighter than it used to be.

| Option | What you get | What it costs the team |
|---|---|---|
| Control Tower, landing zone v4 (recommended) | Account layout, org trail into log archive, region deny control, drift detection, guardrails auditors recognise | An opinionated service that owns some resources; upgrades every so often; Terraform must not touch what it manages |
| AWS Organizations + SCPs + Identity Center, all in Terraform | The same baseline, fully in our code | About a day to write the region-deny, deny-leave-organization, protect-CloudTrail and protect-GuardDuty SCPs, the org trail and the log archive bucket policy; we own every future fix |

Recommendation: keep Control Tower, created through Terraform's landing zone
resource, with CloudTrail, log archive and Config on. Skip Account Factory for
Terraform, which is built for dozens of accounts, not five. Config is cheap at
this size, and auditors ask for its configuration history as evidence.

## R4 to R6: deploys from GitHub-hosted runners

Use GitHub's OIDC token to assume an IAM role per job, with no AWS keys stored
anywhere. Lock a GitHub environment to `main`, and put the role ARN there as an
environment variable rather than a secret. It doesn't need to be secret,
because the role's trust policy does the locking.

How the lock works:

- Each IAM role trusts GitHub's OIDC provider with `aud` = `sts.amazonaws.com`
  and an exact `sub` match on one repo and one environment, for example
  `repo:<org>/<repo>:environment:production`. No wildcards.
- The `production` environment's deployment branch policy allows `main` only.
  That setting works on GitHub Team for private repos, so a workflow on any
  other branch cannot get a production token.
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
| `gha-build-push` | Staging | staging | `ecr:GetAuthorizationToken`; push actions on the app repository only |
| `gha-deploy-staging` | Staging | staging | `ecs:RegisterTaskDefinition`, `DescribeTaskDefinition`; `UpdateService` and `DescribeServices` on the two services; `iam:PassRole` on the task and execution roles with `iam:PassedToService` = `ecs-tasks.amazonaws.com` |
| `gha-deploy-prod` | Prod | production | Pull from the staging repository, push to the prod repository, then the same ECS and PassRole rights as staging, scoped to prod |
| `gha-ops-prod` | Prod | prod-ops | `ecs:RunTask` on the ops task definition family, limited to the prod cluster; `DescribeTasks`; PassRole on the ops roles; read the ops log group |
| `gha-tf-plan` / `gha-tf-apply` | Each | pull request / infra | Read-only plus state read for plan; apply rights for apply. Phase 1, when Terraform applies only from CI |

PassRole is the sensitive right. A role that can register task definitions can
run any image with the task role's permissions. Scope PassRole to named roles
and keep the deploy environment locked to `main`.

Pipeline, in order:

1. Pull request: build and test with no AWS access.
2. Merge to main: build once and push `sha-<commit>` to the staging ECR
   repository. Tags are immutable, images are scanned on push, and the job fails
   on critical findings.
3. Deploy staging by digest. ECS waits for a stable service, and the deployment
   circuit breaker is set to roll back.
4. Deploy prod: copy the same digest into the prod ECR repository, then update
   the service by digest. Prod pulls only from its own account, so the cell
   stays self-contained.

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

Run every ad hoc job as a one-off Fargate task from the same image as the
services. Each job uses a separate `ops` binary and a separate task definition
with its own IAM role and database user. A run file, reviewed like code, says
what to run.

Image:

- Multi-stage build: compile `cmd/api`, `cmd/worker` and `cmd/ops` with
  `CGO_ENABLED=0` in the official Go image, then copy them into distroless
  `static`, `nonroot` tag.
- One image means one digest, one scan and one dependency set for services and
  jobs.
- Distroless has no shell or `psql`, on purpose: nothing runs that wasn't
  compiled and reviewed. A raw SQL fix becomes a `.sql` file embedded with
  `go:embed` and run by `ops sql-apply <name>`, so the reviewed file is exactly
  what runs.
- A separate tools image (Debian slim with `psql`) is a later option if a real
  need shows up. It would get its own review and scan.

Flow:

1. The engineer adds the job code (`ops/jobs/...`) or the SQL file. They also add
   a run file such as `ops/runs/2026-12-12-backfill-x.yaml`, which names the
   job, arguments, tenant, expected maximum rows and ticket.
2. The PR needs approval from an ops approver who is not the author
   (CODEOWNERS). CI runs the job's tests.
3. Merging triggers the ops workflow on that path, in the `prod-ops` environment
   (main only), which assumes `gha-ops-prod`.
4. The workflow calls `aws ecs run-task` with:
   - the ops task definition,
   - private subnets and no public IP,
   - the command from the run file,
   - `startedBy` set to the GitHub run ID,
   - tags for the PR, commit and image digest.
5. The job does a dry run first and stops if the row count passes the run file's
   maximum. Otherwise it applies the change inside a transaction.
6. The workflow polls `describe-tasks` until the task stops, and fails if the
   exit code isn't 0. The CLI's built-in waiter gives up after about 10 minutes,
   so long jobs need a polling loop.

Credentials and access:

- ECS injects a Secrets Manager secret for an `app_ops` database user into the
  ops task definition at start. GitHub never sees it.
- `app_ops` has grants only on what jobs touch and no `BYPASSRLS`, so it sets the
  tenant per transaction like the app. A job that must cross tenants needs a
  separately approved role.
- Phase 1: rotate that password automatically, or move to RDS IAM
  authentication for short-lived tokens.
- ECS Exec stays off in prod, so there is no interactive path around this flow.

Each run leaves this audit trail:

- the PR and its approval,
- the workflow run,
- CloudTrail's `RunTask` event with its tags,
- the task's own start and end record in the audit log group (job, argument
  hash, PR, approver, image digest, rows changed),
- Postgres login logs.

Recurring jobs use EventBridge Scheduler targeting the same ops task definition.
Use Step Functions only when a job has several steps with retries or fan-out.
Avoid GitHub cron for prod jobs: its timing isn't guaranteed, and it gives CI
standing prod access. Schema migrations can use the same one-off task pattern as
a deploy step before the service update.

## Other baseline gaps, in priority order

1. **Load balancer only through Cloudflare (Phase 0).** Right now anyone who finds
   the load balancer's address can skip Cloudflare. Limit its security group to
   Cloudflare's published ranges and turn on authenticated origin pulls, or use
   Cloudflare Tunnel and drop the public listener.
2. **VPC flow logs (Phase 0).** Delivered to the log archive for 180 days. They
   show where egress actually goes and back up the DNS allow-list.
3. **No member-account root credentials (Phase 0).** Organizations centralized
   root access removes them and is free. It strengthens the root-account
   control.
4. **Terraform state (Phase 0).** A versioned, KMS-encrypted S3 state bucket per
   account with S3 native locking. Only the Terraform roles and break-glass SSO
   can write to it.
5. **CERT-In log location (Phase 0 question).** A partner's CERT-In obligation
   says their logs must be kept in India for 180 days, but the region guardrail
   allows only `ap-southeast-1`. Counsel should confirm whether a copy in
   `ap-south-1` is needed before the guardrail is final.
6. **Backups out of the blast radius (Phase 0B).** RDS point-in-time recovery
   lives in the prod account. AWS Backup with vault lock and a copy to another
   account in Singapore stops a compromised prod role from deleting them.

Nothing in the base design looks worth removing. Its phasing of Security Hub,
extra Config rules and customer-managed keys already works.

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

## Decisions needed

- [ ] Enforce the egress allow-list with DNS Firewall from Phase 0 (recommended),
      or accept open NAT egress until a partner asks.
- [ ] Keep Control Tower (recommended), or write the Organizations baseline
      ourselves.
- [ ] Ask counsel whether CERT-In requires the partner's logs to also sit in
      India.

## Sources

- Regional NAT gateways, AWS VPC user guide
- Amazon VPC pricing (regional NAT billed per zone)
- AWS PrivateLink pricing
- AWS Control Tower pricing
- Control Tower landing zone v4 key changes
- GitHub OIDC token claims
- Immutable subject claims for GitHub Actions OIDC tokens
- GitHub deployments and environments
- GitHub pricing
- Amazon ECR exceptions to tag immutability
