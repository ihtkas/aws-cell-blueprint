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
deploy/staging.json           per image: families to register, desired count
deploy/prod.json
deploy/taskdefs/<family>.json task definition templates
infra/bootstrap/              state bucket, applied once per account
infra/management/             organization, member accounts, root access
infra/identity/               Identity Center groups and permission sets
infra/cloudflare-zone/        zone-wide Cloudflare settings
infra/envs/staging/           staging root: the service, database and queue maps
infra/envs/prod/              prod root: the same, with prod values
infra/modules/cell/           everything one account's cell shares, and the wiring
infra/modules/service/
infra/modules/public-routes/
infra/modules/internal-routes/
infra/modules/db-instance/
infra/modules/queue/
.github/workflows/            ci, build, deploy, ops-*
.github/dependabot.yml
.github/CODEOWNERS
```

Account-specific values (account IDs, GitHub IDs, the Cloudflare zone, the
domain, the alert email) go in each root's `terraform.tfvars`, which is
git-ignored. Each root commits a `terraform.tfvars.example`.

## Names

`<env>` is `staging` or `prod`. `<svc>` is a key of the `services` map.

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
  wrong account, and `default_tags` with `project = "aws-cell-blueprint"` and
  `env`.
- State: `backend "s3"` with `region`, `key`, `use_lockfile = true` and
  `encrypt = true` in code; the bucket, `<account-id>-tfstate`, is passed at
  init with `-backend-config=bucket=...`.

| Root | Account | State key |
|---|---|---|
| `bootstrap` | each | `bootstrap.tfstate` |
| `management` | management | `management.tfstate` |
| `identity` | management | `identity.tfstate` |
| `cloudflare-zone` | management | `cloudflare-zone.tfstate` |
| `envs/staging` | staging | `cell.tfstate` |
| `envs/prod` | prod | `cell.tfstate` |

The first apply of `bootstrap` in an account runs before its bucket exists.
A git-ignored `local_override.tf` holding `terraform { backend "local" {} }`
makes that run use local state; delete it, then
`terraform init -migrate-state -backend-config=bucket=<account-id>-tfstate`.

### Environment roots

Each environment root holds its maps and calls `modules/cell`:

```hcl
module "cell" {
  source = "../../modules/cell"
  env    = "staging"
  # account values from terraform.tfvars
  services = {
    orders  = { cpu = 256, memory = 512, port = 8080, priority = 10,
                public_paths = ["/orders", "/orders/*"], callers = ["billing"],
                db_instance = "main" }
    billing = { cpu = 256, memory = 512, port = 8080, db_instance = "main" }
  }
  db_instances = { main = { instance_class = "db.t4g.micro", allocated_storage = 20 } }
  queues = {
    billing-events = { consumer = "billing", producers = ["orders"], visibility_timeout = 60 }
  }
  ecr_keep_images = 50
}
```

A queue lists its producers; the consumer owns the queue, so the access is
declared there and not on the producing service.

`priority` is the listener rule priority, required when a service has
public paths or callers, and unique per environment. It is explicit because
a priority computed from the map's order would move when a service is added.

### `modules/cell` inputs

`env`, `account_id`, `vpc_cidr`, `public_hostname`, `internal_domain`,
`cloudflare_zone_id`, `alert_email`, `ecr_keep_images`, `github_owner`,
`github_owner_id`, `github_repo`, `github_repo_id`, `services`,
`db_instances`, `queues`.

It creates the VPC (two zones; private `/20`s from `cidrsubnet(vpc_cidr, 4, 0..1)`,
public `/24`s from `cidrsubnet(vpc_cidr, 8, 240..241)`), one NAT gateway with
an Elastic IP, the S3 gateway endpoint, the Cloudflare prefix list, the public
ALB with its certificate and Cloudflare records, the internal ALB with its
wildcard certificate and private zone, the cluster, the SNS alert topic, the
`db-bootstrap` repository, the GitHub OIDC provider and CI roles
(`github.tf`, which also outputs `github_role_arns`), and calls the modules
below with `for_each`.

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

`queue`: inputs `env`, `name`, `consumer_task_role_name`,
`producer_task_role_names`, `visibility_timeout`, `alarm_topic_arn`. Creates
the queue, its DLQ, both queue policies, the IAM policies on the consumer and
producer roles, and the DLQ alarm. No outputs.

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

## Deploy files and templates

`deploy/<env>.json`:

```json
{
  "vars": { "InternalDomain": "internal.example.com" },
  "images": {
    "orders": { "families": ["orders", "orders-migrate", "orders-ops"], "desired_count": 1 },
    "billing": { "families": ["billing", "billing-migrate"], "desired_count": 1 },
    "db-bootstrap": { "families": ["db-bootstrap-main"] }
  }
}
```

A fork edits `InternalDomain` to match its `internal_domain` in
`terraform.tfvars`. It is the private zone's name, so committing it is safe.

`deploy/taskdefs/<family>.json` is a `RegisterTaskDefinition` input in Go
`text/template` syntax, with `{{.Env}}`, `{{.AccountID}}`, `{{.Region}}`,
`{{.Image}}` (repository URI with `@sha256:` digest) and `{{.Vars.<Name>}}`.
The family becomes `<env>-<family>`. Each template carries the tag
`cell:security-group`, naming the group its tasks run in.

## cellctl

The workflows' only logic. It reads the account from STS and the region from
`AWS_REGION`.

- `cellctl scan-check --env E --image I --tag T`: waits for the scan of
  `<E>-<I>:<T>` to finish and fails on any critical finding. Prints the
  digest.
- `cellctl deploy --env E --image I --tag T`: checks the scan again, renders
  and registers every family listed for `I` in `deploy/E.json`, runs
  `<I>-migrate` if listed and fails unless it exits 0, then, if a desired
  count is set, updates service `I` and polls its new deployment until
  `rolloutState` is `COMPLETED`, failing on `FAILED` or a timeout.
- `cellctl ops-run --env E --family F [--job J]`: runs the latest revision
  of `<E>-<F>` in the private subnets with the template's security group,
  no public IP, `startedBy` the GitHub run ID, and tags for the commit, the
  actor and the image digest. With `--job`, the command is
  `ops J --key=value ...` from the JSON object in `OPS_INPUTS` (the
  workflow's `toJSON(inputs)`), without the `environment` key, keys sorted.
  Waits for the task to stop and fails unless the container exited 0.

`deploy` and `ops-run` print where the task's logs are, not the logs
themselves: workflow logs in a public repo are public.

## Workflows

| File | Trigger | Environment | Role variable |
|---|---|---|---|
| `ci.yml` | pull request, push to main | none | none |
| `build.yml` | `workflow_dispatch` (image), optional deploy after | `production` on main, else `staging` | `BUILD_PUSH_ROLE_ARN`, plus `PUSH_PROD_ROLE_ARN` on production |
| `deploy.yml` | `workflow_dispatch` and `workflow_call` (image, tag, env) | `staging` or `production` | `DEPLOY_ROLE_ARN` |
| `ops-<job>.yml` | `workflow_dispatch` | `staging-ops` or `prod-ops` | `OPS_ROLE_ARN` |

Inputs reach scripts only through `env:`, never as `${{ inputs.* }}` inside
`run:`. Actions are pinned to commit SHAs.
