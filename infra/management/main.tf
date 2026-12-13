resource "aws_organizations_organization" "this" {
  feature_set = "ALL"

  # sso.amazonaws.com is added by the console Identity Center setup; listing
  # it stops Terraform from removing it.
  aws_service_access_principals = [
    "iam.amazonaws.com",
    "sso.amazonaws.com",
  ]

  enabled_policy_types = ["TAG_POLICY"]
}

resource "aws_organizations_account" "staging" {
  name              = "staging"
  email             = var.staging_email
  close_on_deletion = false

  lifecycle {
    prevent_destroy = true
  }

  depends_on = [aws_organizations_organization.this]
}

resource "aws_organizations_account" "prod" {
  name              = "prod"
  email             = var.prod_email
  close_on_deletion = false

  lifecycle {
    prevent_destroy = true
  }

  depends_on = [aws_organizations_organization.this]
}

resource "aws_iam_organizations_features" "root_access" {
  enabled_features = [
    "RootCredentialsManagement",
    "RootSessions",
  ]

  depends_on = [aws_organizations_organization.this]
}
