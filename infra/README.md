# Infrastructure roots

Apply the roots in this order. `bootstrap`, `management`, `identity` and
`cloudflare-zone` read their values from a git-ignored `terraform.tfvars`;
copy `terraform.tfvars.example` and fill it in. Each non-bootstrap root is
initialised with its account's state bucket:

```sh
terraform init -backend-config=bucket=<account-id>-tfstate
```

## 1. `bootstrap`, in the management account

Signed in as the management account's root user with MFA. The bucket doesn't
exist yet, so the first apply uses local state:

```sh
cd infra/bootstrap
printf 'terraform {\n  backend "local" {}\n}\n' > local_override.tf
terraform init
terraform apply
rm local_override.tf
terraform init -migrate-state -backend-config=bucket=<account-id>-tfstate
```

## 2. `management`, without the cost allocation tags

Creates the organization, the staging and prod accounts, centralized root
access, a monthly budget per member account, the cost anomaly monitor and the
report-only tag policy. Note the account IDs it outputs.

AWS refuses to activate a cost allocation tag it hasn't seen on a resource,
so leave those out until step 7:

```sh
terraform apply \
  -target=aws_organizations_policy_attachment.cell_tags \
  -target=aws_iam_organizations_features.root_access \
  -target=aws_budgets_budget.member \
  -target=aws_ce_anomaly_subscription.email
```

## 3. Identity Center, in the console

Turn on the organization instance of IAM Identity Center in
`ap-southeast-1`. AWS has no API for this step.

## 4. `identity`

Creates the `cell-admins` and `cell-readonly` groups and the `CellAdmin` and
`CellReadOnly` permission sets, assigned in both member accounts. Add users
to the groups by hand in Identity Center. Use SSO from here on.

## 5. `bootstrap`, in staging and prod

Repeat step 1 in each member account, through `OrganizationAccountAccessRole`
or the `CellAdmin` permission set. Once `CellAdmin` works, delete
`OrganizationAccountAccessRole` from each member account.

## 6. The cell in staging and prod, then `cloudflare-zone`

A cell is three roots under `infra/cell/`, each applied in the
environment's account: `platform` once, `data` once per database instance,
and `service` once per service. Their values are the committed
`envs/<env>.tfvars`, the service catalog under `services/`, and a
git-ignored `envs/<env>.local.tfvars` holding that root's identity values;
copy `envs/<env>.local.tfvars.example` and fill it in. Each state's key is
in `docs/build.md`; data and service pass theirs at init.

Apply `platform` first. Set `CLOUDFLARE_API_TOKEN` to a token that can edit
DNS in the zone: each environment creates its ACM validation records and
its public hostname.

```sh
terraform -chdir=infra/cell/platform init -reconfigure \
  -backend-config=bucket=<account-id>-tfstate
terraform -chdir=infra/cell/platform apply \
  -var-file=envs/staging.tfvars -var-file=envs/staging.local.tfvars
```

Then each instance in `services/shared.json`, such as `main`:

```sh
terraform -chdir=infra/cell/data init -reconfigure \
  -backend-config=bucket=<account-id>-tfstate -backend-config=key=data/main.tfstate
terraform -chdir=infra/cell/data apply -var=instance=main \
  -var-file=envs/staging.tfvars -var-file=envs/staging.local.tfvars
```

Then each service under `services/`, in any order, such as `orders`:

```sh
terraform -chdir=infra/cell/service init -reconfigure \
  -backend-config=bucket=<account-id>-tfstate -backend-config=key=service/orders.tfstate
terraform -chdir=infra/cell/service apply -var=service=orders \
  -var-file=envs/staging.tfvars -var-file=envs/staging.local.tfvars
```

Then the same with `prod` in the prod account. `-reconfigure` matters when
one checkout switches between buckets or keys.

Then apply `cloudflare-zone` with the management account's bucket and
`CLOUDFLARE_API_TOKEN` set to the zone-scoped token.

## 7. `management` again

After the first cell apply has tagged resources, apply `management` in full
to activate `cell:env`, `cell:service` and `cell:component` as cost
allocation tags. AWS can take up to a day to see new keys; if it refuses,
apply again later.

## Drift checks

`.github/workflows/drift.yml` plans every cell state daily, as listed by
`cellctl stacks`, and fails on drift. It needs two GitHub environments,
`staging-plan` and `prod-plan`, each with:

- variable `PLAN_ROLE_ARN`: the `gha-plan-<env>` ARN from the platform's
  `github_role_arns` output;
- variables `ACCOUNT_ID`, `PUBLIC_HOSTNAME`, `INTERNAL_DOMAIN`,
  `CLOUDFLARE_ZONE_ID`, `ALERT_EMAIL`, `REPO_OWNER`, `REPO_OWNER_ID`,
  `REPO_NAME` and `REPO_ID`: the values in that environment's
  `envs/<env>.local.tfvars` files (GitHub reserves the `GITHUB_` prefix);
- secret `CLOUDFLARE_API_TOKEN`: a token with read access to the zone, used
  only by the platform plans.
