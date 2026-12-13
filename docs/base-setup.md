# Base setup

> **Status: draft.** Prices are Singapore (`ap-southeast-1`) list prices read
> from the AWS Price List API on 12 Dec 2026.

The minimum needed to run the app and reach it. Deploys are in
[CI/CD](ci-cd.md), and guardrails are in [Security](security.md). Small
settings that only need switching on are kept here.

## Overview

The cell:

- One cell in a single AWS region (Singapore, `ap-southeast-1`).
- Services on ECS Fargate, infrastructure in Terraform.
- CI/CD on GitHub Actions with short-lived AWS roles.
- Three accounts: management, staging, prod.
- Many services, each owning its own databases and queues; see
  [Services and modules](services.md).
- Postgres on RDS.
- Cloudflare in front of the load balancer.
- Outbound traffic limited, by design, to LLM API calls and pulls from partner
  ERP systems.

![Base infrastructure: one cell with two example services, orders and
billing, each with its own database, on shared or separate Postgres
instances](diagrams/base-infra.svg)

This doc uses one public service, `api`, and one `worker` as the example.
The same settings apply to every service, database and queue the modules
create.

Phases: **0** is now. **0B** starts when the database standby goes on. **1** is
later. Staging and prod each get their own copy of the cell in their account.

## Services and stack

Status: **design** = described in these docs; **detail** = needed, but its
settings aren't written down yet; **missing** = not in the design at all;
**enhancement** = in [Security](security.md#enhancements), added after
Phase 0; **later** = not needed for Phase 0.

| Area | Service or tool | Used for | Doc | Status |
|---|---|---|---|---|
| Accounts | AWS Organizations | Three accounts, centralized root access | Base | design |
| Accounts | IAM Identity Center | People signing in to AWS | Base | detail: permission sets |
| Accounts | IAM | Task and execution roles; GitHub OIDC provider and CI roles | Base, CI/CD | design |
| Network | VPC, subnets, internet gateway, route tables | Public subnets for the ALB and NAT, private subnets for tasks and the database | Base | detail: subnet layout and CIDRs |
| Network | NAT gateway, Elastic IP | Outbound calls with a stable address | Base | design |
| Network | S3 gateway endpoint | Image layers and S3 without NAT | Base | design |
| Network | Security groups | Traffic rules | Base | design |
| Traffic in | Cloudflare (DNS, proxy) | Public DNS zone and proxy in front of the ALB | Base | design |
| Traffic in | Application Load Balancer | HTTPS from Cloudflare to the API service | Base | detail: health check path |
| Traffic in | ACM certificate | TLS on the ALB listener, one per account, validated by a DNS-only record in Cloudflare | Base | design |
| Compute | ECR | One repository per service per account; ECS pulls from its own account. Prod holds only `main` images | CI/CD | design |
| Compute | ECS on Fargate | One cluster per account: one service per app service, plus one-off `ops`, `migrate` and `db-bootstrap` tasks, on ARM64 | Base, CI/CD | detail: sizes |
| Traffic between services | One internal ALB, Route 53 private hosted zone | HTTPS calls between services; callers checked by each service | Services | design |
| Compute | Application Auto Scaling | Scaling the services | — | later |
| Data | RDS for PostgreSQL | Any number of instances, each holding one or more services' databases; Graviton class, TLS required | Base, Services | detail: instance, storage, backup retention |
| Data | Secrets Manager | One sequence of JSON secrets per service; one secret per database user | Base, Services | design; detail: who loads the LLM and ERP values |
| Data | KMS | Encryption for RDS, secrets, logs, state | Base | design: customer-managed key for RDS, AWS-managed keys elsewhere |
| Data | S3 | Terraform state | Base | design |
| Operations | CloudWatch Logs | Task logs and Postgres logs, 180 days | Base, CI/CD | design |
| Operations | CloudWatch alarms, SNS | Alerts to email now, Slack later | Base | detail: which alarms |
| Operations | Amazon Q Developer in chat applications | Delivers SNS alerts to Slack | Base | later |
| Operations | SQS standard queues, each with a DLQ | One queue per consumer service | Base, Services | design |
| Operations | AWS Budgets | Alert on unexpected spend | — | missing |
| Jobs | GitHub scheduled workflows | Recurring ops jobs, where late or skipped runs are harmless | CI/CD | design |
| Jobs | EventBridge Scheduler | Recurring ops jobs that must run on time | CI/CD | later |
| Security | Route 53 Resolver DNS Firewall | Egress allow-list | Security | enhancement |
| Security | Service control policies | Region lock; protect the trail and GuardDuty | Security | enhancement |
| Security | CloudTrail (organization trail) | 180-day record of every API call, kept in the management account. Until then, CloudTrail event history keeps 90 days | Security | enhancement |
| Security | AWS Config | Configuration history for auditors | Security | later |
| Security | GuardDuty | Threat detection, on in each account | Security | enhancement; detail: who reads the findings |
| Security | Security Hub | Findings across accounts | Security | later |
| Security | AWS Backup | Locked backup vault in prod | Security | enhancement (0B) |
| Security | AWS Network Firewall | Egress by IP and TLS name | Security | later |
| Delivery | GitHub Team, Actions on GitHub-hosted runners, Dependabot | Code, review, pipelines | CI/CD | design |
| Delivery | Terraform 1.17.3 (`mise.toml`), AWS provider 6.75.0, Cloudflare provider 5.30.0 | Infrastructure | Base | design |
| Delivery | Go, Docker Buildx, GitHub-hosted ARM64 runners | Services, ops jobs, tests; native ARM64 image build | CI/CD | detail: Go version pin |
| External | LLM API, partner ERPs | Outbound calls | Security (allow-list) | design |

## Requirements

| # | Requirement | Recommendation | Phase |
|---|---|---|---|
| R1 | Apps in private subnets can reach the internet | One NAT gateway per cell now; regional NAT across both zones from Phase 0B | 0, 0B |
| R3 | Multi-account AWS baseline | AWS Organizations and Identity Center, in Terraform apart from one console step; no Control Tower | 0 |
| R10 | Member accounts have no usable root credentials | Organizations centralized root access | 0 |
| R11 | Terraform state is protected and auditable | Versioned, encrypted S3 state per account, written only by CI or SSO roles | 0 |

## R3: AWS accounts

Three accounts from AWS Organizations, written in Terraform:

- **Management:** Organizations, Identity Center and billing. It runs no
  workloads.
- **Staging** and **prod:** one copy of the cell each.

IAM Identity Center signs people in. The region lock, the organization trail
and their protection are enhancements in
[Security](security.md#account-guardrails).

`terraform plan` is the drift check.

> **Note: Control Tower.** Not used: for three accounts it adds a service that
> owns resources outside our code and that Terraform must not touch. Worth
> adding if the account count grows a lot, or an auditor wants its control
> catalogue by name. It can enroll an existing
> organization, but expect rework where our SCPs and trail overlap with its own.

**R10:** turn on Organizations centralized root access. It removes
member-account root credentials and is free.

## R1: network and internet access

One zonal NAT gateway per cell for Phase 0. A month is 730 hours.

| Option | What it costs (ap-southeast-1) | Good for | Catch |
|---|---|---|---|
| One zonal NAT gateway | $0.059/hr + $0.059/GB, plus $0.005/hr for its public IP: about $47/month | Phase 0, matches the single-zone database | If its zone fails, the other zone loses egress too |
| Regional NAT gateway, both zones | Billed per zone it runs in: about $93/month for two zones with IPs | Phase 0B, when the database standby goes on | Automatic mode lets AWS manage the IPs; use manual mode if a partner allow-lists our IP |
| fck-nat or a NAT instance | t4g.nano class instance, a few dollars a month | Staging only, if the $47 matters | A server to patch and keep alive, which brings it into scope for host patching and hardening controls |
| Interface VPC endpoints (ECR API, ECR Docker, Logs, Secrets Manager, STS, KMS) | $0.013/hr per zone + $0.01/GB: about $19/month per endpoint across two zones | When NAT data passes about 390 GB a month per service, or a bank asks that AWS traffic never leave the VPC | Six endpoints cost about $114/month, more than the NAT saving at today's volume |
| S3 gateway endpoint | Free | Now; ECR image layers also come from S3 | None |

- **Phase 0:** one zonal NAT gateway with its own Elastic IP, which gives
  partners a stable address. Add the free S3 endpoint.
- **Subnets:** public and private subnets in two Availability Zones from the
  start. An ALB and an RDS subnet group each need two zones, even while the
  database runs in one.
- **Security groups:**
  - ALB: inbound 443 from Cloudflare (below); outbound only to the `api`
    tasks' container port.
  - `api` tasks: inbound on the container port only from the ALB's group.
  - All tasks: outbound TCP 443 to the internet, and TCP 5432 only to the
    database's group.
  - Database: inbound 5432 only from the task groups.
- **Phase 0B:** switch to a regional NAT gateway in both zones when the database
  standby goes on, so one zone can fail without cutting LLM and ERP calls.
- **Later:** add interface endpoints when CloudWatch shows NAT data past the
  break-even.

Which destinations are allowed is decided in [Security](security.md#r2-egress-allow-list).

## Load balancer behind Cloudflare

Cloudflare sits in front of the ALB. The ALB's security group allows inbound
traffic only from a managed prefix list holding Cloudflare's published ranges.
That alone still lets any Cloudflare customer reach the ALB. Locking it to our
zone is in [Security](security.md#r9-load-balancer-only-through-cloudflare).

The target group uses `target_type = ip`, which Fargate's `awsvpc` networking
requires.

## DNS and TLS

The public zone stays on Cloudflare. Its registrar requires Cloudflare's
nameservers, and its proxy, which the origin lock relies on, needs
Cloudflare to host the zone on any plan below Business. Terraform manages the
records with the Cloudflare provider.

Staging and prod share the zone, so ownership is split to stop two stacks
fighting over it:

- A small `cloudflare-zone` Terraform root owns the zone-wide settings below.
- Each account's root owns only its own records: the proxied CNAME from its
  hostname to its ALB, and its ACM validation record.
- One Cloudflare API token, scoped to this zone only, with DNS Edit and Zone
  Settings Edit. It lives in the team password manager, outside AWS, and
  reaches Terraform as `CLOUDFLARE_API_TOKEN`. In Phase 1, when Terraform
  applies from CI, it becomes a secret on the infra GitHub environment.

TLS runs on two connections, each with its own certificate:

| Connection | Certificate |
|---|---|
| Client to Cloudflare | Cloudflare's free edge certificate (Universal SSL), managed by Cloudflare |
| Cloudflare to the ALB | A public ACM certificate on the ALB, one per account |

Hostnames are one level below the zone, so the free edge certificate covers
them: `api.example.com` for prod and `staging-api.example.com` for staging.
A name like `api.staging.example.com` would need Cloudflare's paid Advanced
Certificate Manager.

ACM, in each account:

- One public certificate for that environment's hostnames.
- DNS validation. Terraform writes the validation CNAME in Cloudflare as DNS
  only, not proxied; a proxied record fails validation. ACM renews the
  certificate automatically while the record stays in place.

ALB:

- One HTTPS listener on 443 with the ACM certificate and the
  `ELBSecurityPolicy-TLS13-1-2-Res-PQ-2025-09` policy: TLS 1.2 and 1.3, only
  ECDHE AES-GCM suites on TLS 1.2, and post-quantum hybrid key exchange on
  TLS 1.3. Only Cloudflare connects to the ALB, so the short cipher list
  costs nothing.
- No listener on port 80. Cloudflare redirects HTTP to HTTPS at the edge.

Cloudflare zone settings, in Terraform:

- SSL mode Full (strict), so Cloudflare checks the ALB's certificate.
- Always Use HTTPS.
- Minimum TLS version 1.2.
- HSTS once every hostname serves HTTPS.

A Cloudflare Origin CA certificate could replace ACM on the ALB, but only
Cloudflare trusts it, and once imported into ACM it doesn't renew.

## Compute: ARM64

Fargate tasks and the RDS instance run on ARM64 (Graviton), which is about 20%
cheaper than x86 for the same size. Images are built natively on GitHub's
hosted ARM64 runners.

## Database

- **Encryption:** a customer-managed KMS key in each account, set when the
  database is created. A snapshot encrypted with the AWS-managed `aws/rds` key
  can't be shared with another account, and a database can't change its key
  without a snapshot, copy and restore. The key costs about $1 a month.
- **TLS required:** the parameter group sets `rds.force_ssl = 1` and
  `ssl_min_protocol_version = TLSv1.2`, so the database refuses unencrypted
  connections. Postgres 15 and later default to `force_ssl` on; we set it
  anyway so the plan shows it.
- **Network:** a subnet group in the private subnets of both zones, and the
  security group above.
- **Logging:** the parameter group turns on connection logging, and the
  instance exports its `postgresql` log to CloudWatch, kept 180 days. RDS
  itself keeps logs only a few days.
- **Safety:** deletion protection on, and a final snapshot on delete.
- **Instances and databases:** each service gets its own database, and an
  instance can hold several; see [Services](services.md#databases).
- **Users,** per service database, each with its own secret,
  `<env>/db/<service>/<user>`, in the format Secrets Manager's rotation
  expects:

| User | Used by | Rights |
|---|---|---|
| Master, one per instance | That instance's `db-bootstrap` task only | Managed by RDS, which rotates its secret every 7 days by default |
| Migration | `migrate` task | Owns the schema and its tables |
| App | `api` and `worker` | Reads and writes the tables; can't change the schema |
| Ops | Ops jobs | What the jobs need, granted per job |

Terraform creates each service's three secrets with no value, so no password
lands in Terraform state. The instance's `db-bootstrap` task creates each
service's database, users and grants, and writes each generated password into
its secret. It runs once, as an ops job, before the first migration: the database
is in private subnets, so nothing outside the VPC can reach it.

## Task roles and logs

Every task family has a task role (what the code may call) and an execution
role (what ECS needs to start it). Terraform creates them and a log group per
family, kept 180 days.

| Family | Task role | Execution role |
|---|---|---|
| `api` | `sqs:SendMessage` on the queue; read `<env>/apps/api-*` and the app database user's secret | Pull from its own ECR repository; write to its own log group |
| `worker` | `sqs:ReceiveMessage`, `DeleteMessage`, `ChangeMessageVisibility` on the queue; read `<env>/apps/worker-*` and the app database user's secret | Same |
| `migrate` | Read the migration user's secret | Same |
| `db-bootstrap`, per instance | Read that instance's master secret; `secretsmanager:GetSecretValue` and `PutSecretValue` on the database secrets of the services placed on it | Same |
| Ops jobs | Read the ops user's secret; more per job | Same |

Each task reads its own secrets at start with its task role
([Services](services.md#secrets)); ECS injects none, so execution roles hold
no secret rights. Secrets use the AWS-managed key, so no role needs KMS
rights.

Terraform creates the cluster, the services and these roles. It doesn't own
the task definitions after the first one: CI registers every new revision from
templates in the repo (see [CI/CD](ci-cd.md#r4-to-r6-deploys-from-github-hosted-runners)).
So each `aws_ecs_service` has `lifecycle { ignore_changes = [task_definition,
desired_count] }`, and Terraform creates it with a placeholder revision and a
desired count of 0. Without this, the next apply would roll a service back to
the image Terraform last saw.

## Worker queue

The `worker` service reads from one SQS standard queue. A message can arrive
more than once, so the worker must handle repeats.

- A dead-letter queue: after 5 failed receives a message moves there, and only
  the main queue may send to it. It keeps messages for 14 days.
- Visibility timeout longer than the slowest message takes to process.
- Long polling of 20 seconds.
- Encrypted at rest with SQS-managed keys, and a queue policy that refuses
  requests not using TLS.
- IAM: `api` may only send; `worker` may only receive, delete and change
  visibility.
- An alarm when the DLQ holds any message.

Scaling the worker on queue depth comes later.

## Alerts

CloudWatch alarms publish to one SNS topic per account, with an email
subscription to start. Slack comes later through Amazon Q Developer in chat
applications: Terraform can configure the channel, but someone must approve
the Slack workspace in the AWS console once.

## R11: Terraform state

A versioned, KMS-encrypted S3 state bucket per account, with S3 native locking.
Only the Terraform roles and break-glass SSO can write to it.

## Terraform providers

Every root pins its providers exactly, `aws = "6.75.0"` and
`cloudflare = "5.30.0"`, the latest on 12 Dec 2026. Each root commits its
`.terraform.lock.hcl` with checksums for every machine that runs Terraform:
`terraform providers lock -platform=darwin_arm64 -platform=linux_arm64
-platform=linux_amd64`. Without the Linux checksums, CI fails on the lock file.

Dependabot opens a PR for each new version, and it is reviewed with its plan:

- **AWS** follows semantic versioning; breaking changes come only in a new
  major version, with an upgrade guide. Minor bumps merge routinely.
- **Cloudflare** v5 is generated from Cloudflare's API and puts breaking
  changes in minor releases, so read the changelog before any bump.
- A new major version of either is its own planned change.

## First deploy order

From an empty AWS organization:

1. In the management account, signed in as root with MFA: create its state
   bucket with the `bootstrap` root, then move that root's state into the
   bucket (see [Build](build.md#terraform)).
2. Still there: create the organization and the staging and prod accounts
   with the `management` root, and turn on centralized root access.
   Organizations creates `OrganizationAccountAccessRole` in each member
   account; use it for the first applies there.
3. In the console: turn on the organization instance of IAM Identity Center
   in `ap-southeast-1`. AWS has no API for this step. Then apply the
   `identity` root for groups, permission sets and assignments, and use SSO
   from here on.
4. Create the staging and prod state buckets with the `bootstrap` root, the
   same way as in step 1. Then delete `OrganizationAccountAccessRole` from
   each member account once the SSO admin permission set works. It is a
   standing admin path otherwise.
5. Apply each account's cell, in three roots and in this order: `platform`
   (network, ALBs, ACM, ECS cluster, CI roles), then `data` for each
   database instance (RDS and its `db-bootstrap` roles), then `service` for
   each service (its ECR repository, the service at zero tasks, roles,
   routes, queues, alarms). Then apply the
   `cloudflare-zone` root, whose state lives in the management account.
6. In GitHub settings, by hand: the `staging`, `staging-ops`, `production`,
   `prod-ops`, `staging-plan` and `prod-plan` environments with their branch
   policies; each role's ARN as an environment variable, from the apply's
   outputs; `INTERNAL_DOMAIN` on `staging` and `production`; the fork's
   values and a zone-read `CLOUDFLARE_API_TOKEN` on the two plan
   environments, for the drift check; the `main` ruleset and
   CODEOWNERS; the org's immutable subject claims; run log retention.
7. In each environment, run the `build` workflow for the `db-bootstrap` image
   with a deploy, which registers its task definitions. Then run each
   instance's `db-bootstrap` ops job, which creates the database users.
8. Put a value into each `<env>/apps/<svc>-N` secret, `{}` if the service
   needs none. Terraform creates them empty, and a service won't start
   while one has no value.
9. Build and deploy `orders` and `billing`.

## Missing pieces

1. **Health check.** The `api` health check path.
2. **Alarms.** Which ones: for example 5xx rate, unhealthy targets, failed
   tasks, database CPU and storage, and DLQ depth.
3. **App secret values.** Who loads the LLM API key and partner ERP
   credentials into Secrets Manager, and how they are changed.
4. **People's access.** Identity Center permission sets (for example
   read-only and a break-glass admin) and who holds each.
5. **Database sizing.** Instance class, storage and backup retention.


## Sources

- Regional NAT gateways, AWS VPC user guide
- Amazon VPC pricing (regional NAT billed per zone)
- AWS PrivateLink pricing
