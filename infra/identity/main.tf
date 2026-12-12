data "aws_ssoadmin_instances" "this" {}

locals {
  instance_arn      = one(data.aws_ssoadmin_instances.this.arns)
  identity_store_id = one(data.aws_ssoadmin_instances.this.identity_store_ids)

  member_accounts = {
    staging = var.staging_account_id
    prod    = var.prod_account_id
  }

  groups = {
    cell-admins = {
      permission_set = aws_ssoadmin_permission_set.admin.arn
    }
    cell-readonly = {
      permission_set = aws_ssoadmin_permission_set.readonly.arn
    }
  }

  assignments = {
    for pair in setproduct(keys(local.groups), keys(local.member_accounts)) :
    "${pair[0]}-${pair[1]}" => { group = pair[0], account = pair[1] }
  }
}

resource "aws_identitystore_group" "this" {
  for_each = local.groups

  identity_store_id = local.identity_store_id
  display_name      = each.key
}

resource "aws_ssoadmin_permission_set" "admin" {
  name             = "CellAdmin"
  instance_arn     = local.instance_arn
  session_duration = "PT1H"
}

resource "aws_ssoadmin_managed_policy_attachment" "admin" {
  instance_arn       = local.instance_arn
  permission_set_arn = aws_ssoadmin_permission_set.admin.arn
  managed_policy_arn = "arn:aws:iam::aws:policy/AdministratorAccess"
}

resource "aws_ssoadmin_permission_set" "readonly" {
  name         = "CellReadOnly"
  instance_arn = local.instance_arn
}

resource "aws_ssoadmin_managed_policy_attachment" "readonly" {
  instance_arn       = local.instance_arn
  permission_set_arn = aws_ssoadmin_permission_set.readonly.arn
  managed_policy_arn = "arn:aws:iam::aws:policy/ReadOnlyAccess"
}

resource "aws_ssoadmin_account_assignment" "this" {
  for_each = local.assignments

  instance_arn       = local.instance_arn
  permission_set_arn = local.groups[each.value.group].permission_set
  principal_type     = "GROUP"
  principal_id       = aws_identitystore_group.this[each.value.group].group_id
  target_type        = "AWS_ACCOUNT"
  target_id          = local.member_accounts[each.value.account]

  # Attach the policies before the permission sets are provisioned to accounts.
  depends_on = [
    aws_ssoadmin_managed_policy_attachment.admin,
    aws_ssoadmin_managed_policy_attachment.readonly,
  ]
}
