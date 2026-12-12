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
- Postgres on RDS.
- Cloudflare in front of the load balancer.
- Outbound traffic limited, by design, to LLM API calls, tracing, and pulls from
  partner ERP systems.

Phases: **0** is now. **0B** starts when the database standby goes on. **1** is
later. Staging and prod each get their own copy of the cell in their account.

## Services and stack

Status: **design** = described in these docs; **detail** = needed, but its
settings aren't written down yet; **missing** = not in the design at all;
**enhancement** = in [Security](security.md#enhancements), added after
Phase 0; **later** = not needed for Phase 0.

| Area | Service or tool | Used for | Doc | Status |
|---|---|---|---|
| Accounts | AWS Organizations | Three accounts, SCPs, centralized root access | Base | design |
| Accounts | IAM Identity Center | People signing in to AWS | Base | detail: permission sets |
| Accounts | IAM | Task and execution roles, GitHub OIDC provider, CI roles | CI/CD | design |
| Network | VPC, subnets, internet gateway, route tables | Public subnets for the ALB and NAT, private subnets for tasks and the database | Base | detail: subnet layout and CIDRs |
| Network | NAT gateway, Elastic IP | Outbound calls with a stable address | Base | design |
| Network | S3 gateway endpoint | Image layers and S3 without NAT | Base | design |
| Network | Security groups | Traffic rules | Base | design |
| Traffic in | Cloudflare (DNS, proxy) | Public hostname in front of the ALB | Base | detail: DNS assumed on Cloudflare |
| Traffic in | Application Load Balancer | HTTPS from Cloudflare to the API service | Base | detail: listener, target group, health check |
| Traffic in | ACM certificate | TLS on the ALB listener | Base | missing |
| Compute | ECR | Image store per account; ECS pulls the image from it | CI/CD | design |
| Compute | ECS on Fargate | `api` and `worker` services, one-off `ops` tasks | Base, CI/CD | detail: CPU architecture, sizes |
| Compute | Application Auto Scaling | Scaling the services | — | later |
| Data | RDS for PostgreSQL | App database | Base | detail: instance, storage, backup retention, parameters |
| Data | Secrets Manager | Database users, LLM API key, partner ERP credentials | Base, CI/CD | detail: only the ops job secret is named |
| Data | KMS | Encryption for RDS, secrets, logs, state | Base | design: customer-managed key for RDS, AWS-managed keys elsewhere |
| Data | S3 | Terraform state, organization trail | Base | design |
| Operations | CloudWatch Logs | Task logs, ops audit log group, 180 days | Base, CI/CD | design |
| Operations | CloudWatch alarms and a notification target | Alerts on errors, failed tasks, database health | — | missing |
| Operations | Trace export | Sending traces to the tracing vendor | — | missing |
| Operations | Worker trigger | What gives `cmd/worker` its work | — | missing |
| Operations | AWS Budgets | Alert on unexpected spend | — | missing |
| Jobs | EventBridge Scheduler | Recurring ops jobs | CI/CD | design |
| Security | Route 53 Resolver DNS Firewall | Egress allow-list | Security | enhancement |
| Security | CloudTrail (organization trail) | Audit trail, kept in the management account | Security | enhancement |
| Security | AWS Config | Configuration history for auditors | Security | later |
| Security | GuardDuty | Threat detection, on in each account | Security | enhancement; detail: who reads the findings |
| Security | Security Hub | Findings across accounts | Security | later |
| Security | AWS Backup | Locked backup vault in prod | Security | enhancement (0B) |
| Security | AWS Network Firewall | Egress by IP and TLS name | Security | later |
| Delivery | GitHub Team, Actions on GitHub-hosted runners, Dependabot | Code, review, pipelines | CI/CD | design |
| Delivery | Terraform 1.17.3 (`mise.toml`), AWS provider 6.x | Infrastructure | CI/CD | design |
| Delivery | Go, Docker Buildx | Services, ops jobs, tests; image build | CI/CD | detail: Go version pin |
| External | LLM API, tracing vendor, partner ERPs | Outbound calls | Security (allow-list) | design |

## Requirements

| # | Requirement | Recommendation | Phase |
|---|---|---|---|
| R1 | Apps in private subnets can reach the internet | One NAT gateway per cell now; regional NAT across both zones from Phase 0B | 0, 0B |
| R3 | Multi-account, region-locked, audit-ready AWS baseline | AWS Organizations, Identity Center and SCPs, all in Terraform; no Control Tower | 0 |
| R10 | Member accounts have no usable root credentials | Organizations centralized root access | 0 |
| R11 | Terraform state is protected and auditable | Versioned, encrypted S3 state per account, written only by CI or SSO roles | 0 |

## R3: AWS accounts

Three accounts from AWS Organizations, written in Terraform:

- **Management:** Organizations, SCPs, Identity Center, billing and the
  organization trail. It runs no workloads.
- **Staging** and **prod:** one copy of the cell each.

IAM Identity Center signs people in. The SCPs and the trail's protection are
in [Security](security.md#account-guardrails).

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
  partners a stable address. Add the free S3 endpoint. Task security groups
  allow outbound TCP 443 to the internet, and TCP 5432 only to the database's
  security group.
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

## R11: Terraform state

A versioned, KMS-encrypted S3 state bucket per account, with S3 native locking.
Only the Terraform roles and break-glass SSO can write to it.

## Missing pieces

1. **TLS on the ALB.** Cloudflare in Full (strict) mode needs a valid
   certificate on the ALB. Either an ACM public certificate validated through
   a DNS record in Cloudflare, or a Cloudflare Origin CA certificate imported
   into ACM.
2. **Public DNS.** The docs assume Cloudflare holds the zone. If not, a
   Route 53 public hosted zone is needed.
3. **ALB details.** An HTTPS listener, one target group for `api`, and its
   health check path.
4. **Worker trigger.** What feeds `cmd/worker`: a queue (SQS), polling the
   database, or a schedule. A queue adds SQS to the stack.
5. **CPU architecture.** ARM64 (Graviton) costs less on Fargate and GitHub
   has hosted ARM64 runners. It decides how the image is built.
6. **Alerting.** Which alarms, and where they go (SNS to email or chat).
7. **Trace export.** The app sends traces straight to the vendor, or through a
   collector sidecar in each task.
8. **App secrets.** The app's database user, the migration user, the
   LLM API key and partner ERP credentials, each in Secrets Manager.
9. **State bootstrap.** The state bucket has to exist before the first
   Terraform apply in each account. One small bootstrap step creates it.
10. **People's access.** Identity Center permission sets (for example
    read-only and a break-glass admin) and who holds each.
11. **Database sizing.** Instance class, storage, backup retention and the
    parameter group (connection and statement logging).

The database is encrypted with a customer-managed KMS key in each account,
set when it is created. A snapshot encrypted with the AWS-managed `aws/rds` key
can't be shared with another account, and a database can't change its key
without a snapshot, copy and restore. The key costs about $1 a month.

## Decisions needed


## Sources

- Regional NAT gateways, AWS VPC user guide
- Amazon VPC pricing (regional NAT billed per zone)
- AWS PrivateLink pricing
