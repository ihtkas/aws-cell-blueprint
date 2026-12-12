# Infrastructure roots

Apply the roots in this order. Each root reads its values from a git-ignored
`terraform.tfvars`; copy `terraform.tfvars.example` and fill it in. Each
non-bootstrap root is initialised with its account's state bucket:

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

## 2. `management`

Creates the organization, the staging and prod accounts, and centralized root
access. Note the account IDs it outputs.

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

## 6. Environment roots, then `cloudflare-zone`

Apply `envs/staging` and `envs/prod` in their accounts, with
`CLOUDFLARE_API_TOKEN` set to a token that can edit DNS in the zone: each
creates its ACM validation records and its public hostname. Then apply
`cloudflare-zone` with the management account's bucket and
`CLOUDFLARE_API_TOKEN` set to the zone-scoped token.
