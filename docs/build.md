# Build layout and conventions

> **Status: draft.** How the code implements [base setup](base-setup.md),
> [services](services.md) and [CI/CD](ci-cd.md). Where this doc and the
> design docs disagree, fix one of them.

## Layout

```
mise.toml                     Go and Terraform versions
go.mod                        one Go module for every binary
Dockerfile                    one image recipe; build arg TARGET picks the binary
cmd/orders/                   mock service: HTTP API, database, sends to a queue
cmd/billing/                  mock worker: reads the queue, calls orders
cmd/db-bootstrap/             creates databases, users and their secrets
cmd/cellctl/                  CI tool: scan check, deploy, ops runs
internal/secrets/             merges a service's JSON secret parts
internal/s2s/                 caller identity between services
internal/pg/                  Postgres connection from a database user secret
internal/migrate/             runs embedded SQL migrations
services/<svc>/service.json   one service: routing, callers, database, per-env sizes
services/<svc>/taskdefs/      its task definition templates, one per family
services/shared.json          shared resources: database instances, queues
services/db-bootstrap/taskdef.json  the db-bootstrap template, one family per instance
infra/bootstrap/              state bucket, applied once per account
infra/management/             organization, member accounts, root access
infra/identity/               Identity Center groups and permission sets
infra/cloudflare-zone/        zone-wide Cloudflare settings
infra/cell/platform/          what the cell shares: network, ALBs, cluster, CI roles
infra/cell/data/              one database instance per state
infra/cell/service/           one service per state: its resources, routes, queues
infra/cell/<root>/envs/       per environment: committed <env>.tfvars, git-ignored <env>.local.tfvars
infra/modules/platform/       the platform's resources
infra/modules/service/
infra/modules/public-routes/
infra/modules/internal-routes/
infra/modules/db-instance/
infra/modules/queue/
.github/workflows/            ci, build, deploy, drift, ops-*
.github/dependabot.yml
.github/CODEOWNERS
```

Values have three homes:

1. Blueprint defaults, in the modules.
2. Environment choices (VPC CIDR, sizes, ECR retention), committed in
   `infra/cell/<root>/envs/<env>.tfvars` and in the catalog under `services/`.
3. Fork identity (account IDs, GitHub IDs, the Cloudflare zone, the domains,
   the alert email), git-ignored: `infra/cell/<root>/envs/<env>.local.tfvars`
   for the cell roots, each holding only that root's variables, `terraform.tfvars` for the others. Each commits an
   `.example` file.

## Names

`<env>` is `staging` or `prod`. `<svc>` is a directory under `services/`
holding a `service.json`, and `<instance>` a key of `db_instances` in
`services/shared.json`. Both match `^[a-z][a-z0-9-]{1,19}$`, so
`<env>-<svc>-…` names stay within the 32 characters AWS allows for target
groups and load balancers.

| Thing | Name |
|---|---|
| ECS cluster | `<env>-cell` |
| ECS service | `<svc>` |
| Task definition families | `<env>-<svc>`, `<env>-<svc>-migrate`, `<env>-<svc>-ops`, `<env>-db-bootstrap-<instance>` |
| ECR repository | `<env>-<svc>`, and one `<env>-db-bootstrap` |
| Log group | `/ecs/<env>-<family-suffix>`, such as `/ecs/staging-orders-migrate`; 180 days |
| Execution role | `/cell-exec/<env>-<svc>-exec`, `/cell-exec/<env>-db-bootstrap-<instance>-exec` |
| Service and migrate task roles | `/cell-tasks/<env>-<svc>-task`, `/cell-tasks/<env>-<svc>-migrate-task` |
| Ops and db-bootstrap task roles | `/cell-ops/<env>-<svc>-ops-task`, `/cell-ops/<env>-db-bootstrap-<instance>-task` |
| Security group | `<env>-<svc>`, `<env>-db-<instance>`, `<env>-db-bootstrap-<instance>`, `<env>-public-alb`, `<env>-internal-alb`; each with a `Name` tag equal to its name |
| App secrets | `<env>/apps/<svc>-1`, `-2`, … |
| Database user secrets | `<env>/db/<svc>/migration`, `/app`, `/ops` |
| Database and users | database `<svc>` with `-` as `_`; users `<svc>_migration`, `<svc>_app`, `<svc>_ops` |
| RDS instance | `<env>-<instance>` |
| Queue | `<env>-<queue>`, dead-letter queue `<env>-<queue>-dlq` |
| Internal host | `<svc>.<internal_domain>`, such as `orders.internal.example.com` |
| Private subnets | tag `cell:tier = private` |

The IAM paths let CI roles scope `iam:PassRole` without listing every role:
deploy roles may pass `/cell-tasks/*`, `/cell-ops/*` and `/cell-exec/*`; ops
roles only `/cell-ops/*` and `/cell-exec/*`. An STS assumed-role ARN carries
the role name without its path, which is what service-to-service checks
compare.

## Terraform

- Terraform 1.17.3, `aws = "6.75.0"`, `cloudflare = "5.30.0"`, pinned exactly
  in every root. Each root commits a lock file made with
  `terraform providers lock -platform=darwin_arm64 -platform=linux_arm64 -platform=linux_amd64`.
- Region `ap-southeast-1`. Each root's AWS provider sets
  `allowed_account_ids = [var.account_id]` so a root can't be applied to the
  wrong account, and `default_tags` (see Tags).
- State: `backend "s3"` with `region`, `key`, `use_lockfile = true` and
  `encrypt = true` in code; the bucket, `<account-id>-tfstate`, is passed at
  init with `-backend-config=bucket=...`.

| Root | Account | State key |
|---|---|---|
| `bootstrap` | each | `bootstrap.tfstate` |
| `management` | management | `management.tfstate` |
| `identity` | management | `identity.tfstate` |
| `cloudflare-zone` | management | `cloudflare-zone.tfstate` |
| `cell/platform` | staging, prod | `platform.tfstate` |
| `cell/data` | staging, prod | `data/<instance>.tfstate` |
| `cell/service` | staging, prod | `service/<svc>.tfstate` |

Checks and guards:

- `cellctl check-catalog` validates the whole catalog in CI: names match the
  pattern above, every environment is present with its sizes, callers, queue
  producers and consumers, and `db_instance` name things that exist,
  priorities are unique, and each service has `taskdefs/<svc>.json`, plus
  `<svc>-migrate.json` exactly when it has a database. No single state sees the whole cell, so these
  checks live in Go.
- Stateful resources carry `prevent_destroy`: the RDS instance, the KMS keys
  and the state bucket. RDS also has `deletion_protection` and takes a final
  snapshot. KMS keys have a 30-day deletion window.
- The `management` root holds a monthly budget per member account and a
  Cost Anomaly Detection monitor, both alerting the alert email.
- Each cell root has `tests/plan.tftest.hcl`, planning it for both
  environments against mock providers: the service root for every service
  in the catalog, the data root for every instance.

The first apply of `bootstrap` in an account runs before its bucket exists.
A git-ignored `local_override.tf` holding `terraform { backend "local" {} }`
makes that run use local state; delete it, then
`terraform init -migrate-state -backend-config=bucket=<account-id>-tfstate`.

### The cell roots

A cell is three roots, so a change plans only what it touches, two teams
can apply at once, and a bad edit can't reach the network or another
service. Each root runs once per environment, and data and service once
per instance or service, with the state key naming it:

```
terraform -chdir=infra/cell/service init \
  -backend-config=bucket=<account-id>-tfstate -backend-config=key=service/orders.tfstate
terraform -chdir=infra/cell/service apply -var=service=orders \
  -var-file=envs/staging.tfvars -var-file=envs/staging.local.tfvars
```

| Root | Variables beyond `env` and identity | Creates |
|---|---|---|
| `platform` | `vpc_cidr` | VPC and subnets, NAT, S3 endpoint, both ALBs and their listeners, certificates, Cloudflare records, private zone, cluster, alert topic, the `db-bootstrap` repository, the GitHub OIDC provider and CI roles |
| `data` | `instance` | the instance through `modules/db-instance`, for the services the catalog places on it |
| `service` | `service`, `ecr_keep_images` | the service through `modules/service`, its public and internal routes, the queues it consumes, its grants to send to the queues it produces to, and the internal ALB rules for its calls |

Order on a first apply: platform, then each data instance, then the
services in any order. A service doesn't depend on another service's state:
a producer is granted `sqs:SendMessage` on the queue's ARN, built from its
name, in its own state, and the queue's own policy only denies non-TLS
access.

The roots don't read each other's state. A lower layer's resources are
found by name or tag with `data` sources:

| Looked up | By |
|---|---|
| VPC | tag `Name = <env>-cell` |
| Private subnets | that VPC and tag `cell:tier = private` |
| Cluster | name `<env>-cell` |
| ALBs | names `<env>-public`, `<env>-internal`; their listeners by port 443 |
| ALB and database security groups | tag `Name`: `<env>-public-alb`, `<env>-internal-alb`, `<env>-db-<instance>` |
| Private zone | `internal_domain`, private, in the VPC |
| Alert topic | name `<env>-alerts` |
| `db-bootstrap` repository | name `<env>-db-bootstrap` |

The VPC CIDRs don't overlap (`10.10.0.0/16`, `10.20.0.0/16`), so a later
peering or VPN can't collide. Subnets are derived from `vpc_cidr` and never
listed. `allowed_account_ids` stops one environment's files from being
applied to the other's account.

The data and service roots read the catalog, `services/*/service.json` and
`services/shared.json`, and pick the values for `var.env`.

`cellctl stacks` prints every state as a JSON array, for workflow matrices:
`[{"env":"staging","root":"platform","key":"platform.tfstate"},
{"env":"staging","root":"data","key":"data/main.tfstate","instance":"main"},
{"env":"staging","root":"service","key":"service/orders.tfstate","service":"orders"}, ...]`.

## Catalog

`services/<svc>/service.json`:

```json
{
  "port": 8080,
  "priority": 10,
  "public_paths": ["/orders", "/orders/*"],
  "callers": ["billing"],
  "db_instance": "main",
  "envs": {
    "staging": { "cpu": 256, "memory": 512, "desired_count": 1 },
    "prod": { "cpu": 256, "memory": 512, "desired_count": 1 }
  }
}
```

`priority`, `public_paths`, `callers`, `db_instance` and `secret_parts`
(default 1) are optional. `desired_count` is the service's task count after
a deploy.

`services/shared.json`:

```json
{
  "db_instances": {
    "main": { "envs": {
      "staging": { "instance_class": "db.t4g.micro", "allocated_storage": 20 },
      "prod": { "instance_class": "db.t4g.small", "allocated_storage": 20 }
    } }
  },
  "queues": {
    "billing-events": { "consumer": "billing", "producers": ["orders"], "visibility_timeout": 60 }
  }
}
```

A queue lists its producers; the consumer owns the queue, so the access is
declared there and not on the producing service.

`priority` is the listener rule priority, required when a service has
public paths or callers, and unique across services. It is explicit because
a priority computed from the order would move when a service is added.

Adding a service is a new `services/<svc>/` directory and its `cmd/<svc>/`.
CODEOWNERS can name a team per directory.

## Tags

| Tag | Value | Set by |
|---|---|---|
| `cell:project` | `aws-cell-blueprint` | provider `default_tags` |
| `cell:env` | `staging` or `prod` | provider `default_tags`; cellctl |
| `cell:root` | the root's path under `infra/`, such as `cell/service` | provider `default_tags` |
| `cell:service` | `<svc>`, or `shared` | each module; cellctl |
| `cell:component` | on shared resources: `network`, `edge`, `cluster`, `ci`, `db-<instance>`, `queue-<queue>` | the platform, db-instance and queue modules; cellctl for db-bootstrap |

Every taggable resource a module creates carries `cell:service`, and shared
ones `cell:component` too. Terraform can't set `default_tags` per module, so
the modules set these on each resource. ECS services set
`propagate_tags = "SERVICE"` and `enable_ecs_managed_tags = true`; cellctl
tags each task definition it registers with `cell:env`, `cell:service` and,
for db-bootstrap, `cell:component`, and runs tasks with
`propagateTags = TASK_DEFINITION`, so Fargate cost carries the service.

The `management` root activates `cell:env`, `cell:service` and
`cell:component` as cost allocation tags. AWS accepts that only after it has
seen the keys on a resource, so the first `management` apply targets
everything else, and a second, full apply follows the first cell apply.
An Organizations tag policy on the root defines the keys and the allowed
`cell:env` values, and reports resources whose values or casing differ; it
denies nothing. It doesn't report resources missing a tag: AWS checks that
only for infrastructure-as-code deployments with the provider's tag policy
validation turned on, which this build doesn't do.

No tag lists the services on a shared resource: Cost Explorer can't group
by a list, and the value would go stale. Which services share an instance is
in `services/*/service.json`.

### `modules/platform` inputs

`env`, `account_id`, `vpc_cidr`, `public_hostname`, `internal_domain`,
`cloudflare_zone_id`, `alert_email`, `github_owner`, `github_owner_id`,
`github_repo`, `github_repo_id`.

It creates the VPC (two zones; private `/20`s from `cidrsubnet(vpc_cidr, 4, 0..1)`,
public `/24`s from `cidrsubnet(vpc_cidr, 8, 240..241)`), one NAT gateway with
an Elastic IP, the S3 gateway endpoint, the Cloudflare prefix list, the public
ALB with its certificate and Cloudflare records, the internal ALB with its
wildcard certificate and private zone, the cluster, the SNS alert topic, the
`db-bootstrap` repository (keeping its newest 50 images), the GitHub OIDC
provider and CI roles (`github.tf`, which also outputs `github_role_arns`).
It knows nothing of the services.

### Module interfaces

`service`:

| Input | Meaning |
|---|---|
| `env`, `name`, `cpu`, `memory`, `port` | |
| `cluster_arn`, `vpc_id`, `private_subnet_ids` | |
| `target_group_arns` | Target groups to register with, from the route modules |
| `alb_security_group_ids` | ALBs in front of it: the service allows ingress from them, and adds their egress to it |
| `secret_parts` | Number of `<env>/apps/<svc>-N` secrets, at least 1 |
| `has_db` | Whether the service has a database. A flag, because the instance's group id isn't known until apply |
| `db_security_group_id` | The instance's group, or null when the service has no database |
| `ecr_keep_images` | |

Outputs: `security_group_id`, `task_role_name`.

It creates the repository and its lifecycle policy, log groups, roles,
security group, empty secrets, a placeholder task definition (image
`<repository-url>:placeholder`, ARM64) and the ECS service at 0 tasks with
`ignore_changes = [task_definition, desired_count]` and the circuit breaker
set to roll back. With a database it also creates the migrate and ops roles,
their log groups, the three user secrets, and the 5432 rules both ways
between its group and the instance's. All tasks may send 443 anywhere.

`public-routes`: inputs `env`, `name`, `port`, `vpc_id`, `listener_arn`,
`priority`, `paths`. Creates a target group (`ip`, HTTP, health check
`/healthz`) and a listener rule on the paths. Output `target_group_arn`,
depending on the rule, so ECS never sees a target group without a load
balancer.

`internal-routes`: inputs `env`, `name`, `port`, `vpc_id`, `listener_arn`,
`priority`, `internal_domain`, `private_zone_id`, `alb_dns_name`,
`alb_zone_id`. Creates a target group, a host-header rule for
`<name>.<internal_domain>` and an alias record. Output `target_group_arn`,
the same way.

`db-instance`: inputs `env`, `name`, `instance_class`, `allocated_storage`,
`vpc_id`, `private_subnet_ids`, `service_db_secret_arns`,
`db_bootstrap_repository_arn`. Creates the KMS key, parameter group, subnet
group, security group, log group, the instance (RDS-managed master password),
and the `db-bootstrap` task and execution roles, log group and security
group. Output `security_group_id`.
`service_db_secret_arns` holds ARN patterns built from the names,
`arn:aws:secretsmanager:<region>:<account>:secret:<env>/db/<svc>/*`, one per
service on the instance; reading the service module's secrets instead would
make the two module calls depend on each other.

`queue`: inputs `env`, `name`, `consumer`, `consumer_task_role_name`,
`visibility_timeout`, `alarm_topic_arn`. Creates the queue, its DLQ, their
TLS-only queue policies, the IAM policy on the consumer's role, and the DLQ
alarm. No outputs. Producers' grants are in their own service states.

## Images

One `Dockerfile`, built with `--build-arg TARGET=<name>` for `cmd/<name>`, on
a pinned Go image, into a pinned distroless static image running as nonroot.
The binary is `/app`. Images are tagged `sha-<commit>`.

An app binary takes a subcommand:

- `serve`: the service.
- `migrate`: applies the embedded migrations with the migration user.
- `ops <job> --flag=value ...`: an ops job, with the ops user.

## Runtime settings

Every task gets these environment variables from its template:

| Variable | Meaning |
|---|---|
| `APP_ENV` | `staging` or `prod` |
| `SECRET_PARTS` | Comma-separated names of the app secret parts |
| `DB_SECRET_ID` | The database user secret this family uses |
| `PORT` | Container port, for services |
| `S2S_CALLERS` | Comma-separated services allowed to call this one |
| `QUEUE_URL` | The queue a worker reads, or a producer sends to |
| `ORDERS_URL` | Base URL of orders, for its callers |
| `DB_INSTANCE`, `SERVICES` | For `db-bootstrap`: the RDS identifier, and the services placed on it |

A database user secret holds `engine`, `host`, `port`, `username`,
`password` and `dbname`, the format Secrets Manager rotation uses.
Connections use `sslmode=verify-full` with the regional RDS CA bundle
embedded in `internal/pg`.

Service-to-service calls carry an `X-Cell-Auth` header: a presigned
`sts:GetCallerIdentity` request, valid 60 seconds, with `X-Cell-Callee:
<callee>` among its signed headers. The callee sends it only to the regional
STS endpoint, and accepts the call if the role in the returned ARN is
`<env>-<caller>-task` in its own account, the caller is in `S2S_CALLERS`, and
the signed callee is itself.

## Templates

`services/<svc>/taskdefs/<family>.json` and
`services/db-bootstrap/taskdef.json` are `RegisterTaskDefinition` inputs in
Go `text/template` syntax, with:

| Field | Value |
|---|---|
| `{{.Env}}`, `{{.AccountID}}`, `{{.Region}}` | |
| `{{.Image}}` | repository URI with `@sha256:` digest |
| `{{.CPU}}`, `{{.Memory}}` | the service's sizes for the environment |
| `{{.InternalDomain}}` | from the `INTERNAL_DOMAIN` environment variable |
| `{{.Instance}}`, `{{.Services}}` | db-bootstrap only: the instance key, and the comma-separated services placed on it |

A service's families are its template files: `<svc>` is the service,
`<svc>-migrate` runs before it, any other is an ops job. db-bootstrap has
one family per instance, `db-bootstrap-<instance>`. A family registers as
`<env>-<family>`. Each template carries the tag `cell:security-group`,
naming the group its tasks run in.

## cellctl

The workflows' only logic. It reads the account from STS and the region from
`AWS_REGION`.

- `cellctl scan-check --env E --image I --tag T`: waits for the scan of
  `<E>-<I>:<T>` to finish and fails on any critical finding. Prints the
  digest.
- `cellctl deploy --env E --image I --tag T`: checks the scan again, renders
  and registers every family of `I` (see Templates), runs `<I>-migrate` if
  it has one and fails unless it exits 0, then, for a service, updates
  service `I` to its `desired_count` and polls its new deployment until
  `rolloutState` is `COMPLETED`, failing on `FAILED` or a timeout.
- `cellctl ops-run --env E --family F [--job J]`: runs the latest revision
  of `<E>-<F>` in the private subnets with the template's security group,
  no public IP, `startedBy` the GitHub run ID, and tags for the commit, the
  actor and the image digest, and `propagateTags = TASK_DEFINITION`. With `--job`, the command is
  `ops J --key=value ...` from the JSON object in `OPS_INPUTS` (the
  workflow's `toJSON(inputs)`), without the `environment` key, keys sorted.
  Waits for the task to stop and fails unless the container exited 0.

`deploy` and `ops-run` print where the task's logs are, not the logs
themselves: workflow logs in a public repo are public.

## Workflows

| File | Trigger | Environment | Role variable |
|---|---|---|---|
| `ci.yml` | pull request, push to main | none | none; runs `cellctl check-catalog` and every root's plan test |
| `build.yml` | `workflow_dispatch` (image), optional deploy after | `production` on main, else `staging` | `BUILD_PUSH_ROLE_ARN`, plus `PUSH_PROD_ROLE_ARN` on production |
| `deploy.yml` | `workflow_dispatch` and `workflow_call` (image, tag, env) | `staging` or `production` | `DEPLOY_ROLE_ARN` |
| `ops-<job>.yml` | `workflow_dispatch` | `staging-ops` or `prod-ops` | `OPS_ROLE_ARN` |
| `drift.yml` | daily schedule, `workflow_dispatch` | `staging-plan` and `prod-plan` | `PLAN_ROLE_ARN` |

`deploy.yml` passes the `INTERNAL_DOMAIN` environment variable to cellctl.
`drift.yml` runs `terraform plan -detailed-exitcode -lock=false` on every
state from `cellctl stacks`, one matrix job each, and fails on drift. The plan itself goes nowhere:
it names accounts, ARNs and domains, and workflow logs in a public repo are
public. Reading it needs SSO. The fork identity values come from the
environment's variables as `TF_VAR_*`, and the Cloudflare token from its
`CLOUDFLARE_API_TOKEN` secret, with read access to the zone. The plan role,
`gha-plan-<env>`, has `ReadOnlyAccess` and read access to the state
bucket.

Inputs reach scripts only through `env:`, never as `${{ inputs.* }}` inside
`run:`. Actions are pinned to commit SHAs.
