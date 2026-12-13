locals {
  github_region      = data.aws_region.current.region
  github_arn_prefix  = "${local.github_region}:${var.account_id}"
  github_cluster_arn = "arn:aws:ecs:${local.github_arn_prefix}:cluster/${var.env}-cell"
  github_subject     = "repo:${var.github_owner}@${var.github_owner_id}/${var.github_repo}@${var.github_repo_id}:environment:"

  github_roles = var.env == "staging" ? {
    gha-build-push     = { environments = ["staging", "production"], policy = data.aws_iam_policy_document.github_push.json }
    gha-deploy-staging = { environments = ["staging"], policy = data.aws_iam_policy_document.github_deploy.json }
    gha-ops-staging    = { environments = ["staging-ops"], policy = data.aws_iam_policy_document.github_ops.json }
    gha-plan-staging   = { environments = ["staging-plan"], policy = data.aws_iam_policy_document.github_plan.json }
    } : {
    gha-push-prod   = { environments = ["production"], policy = data.aws_iam_policy_document.github_push.json }
    gha-deploy-prod = { environments = ["production"], policy = data.aws_iam_policy_document.github_deploy.json }
    gha-ops-prod    = { environments = ["prod-ops"], policy = data.aws_iam_policy_document.github_ops.json }
    gha-plan-prod   = { environments = ["prod-plan"], policy = data.aws_iam_policy_document.github_plan.json }
  }
}

resource "aws_iam_openid_connect_provider" "github" {
  tags           = local.tags.ci
  url            = "https://token.actions.githubusercontent.com"
  client_id_list = ["sts.amazonaws.com"]
}

data "aws_iam_policy_document" "github_trust" {
  for_each = local.github_roles

  statement {
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = [aws_iam_openid_connect_provider.github.arn]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "token.actions.githubusercontent.com:sub"
      values   = [for e in each.value.environments : "${local.github_subject}${e}"]
    }
  }
}

resource "aws_iam_role" "github" {
  for_each = local.github_roles
  tags     = local.tags.ci

  name               = each.key
  assume_role_policy = data.aws_iam_policy_document.github_trust[each.key].json
}

resource "aws_iam_role_policy" "github" {
  for_each = local.github_roles

  name   = each.key
  role   = aws_iam_role.github[each.key].id
  policy = each.value.policy
}

data "aws_iam_policy_document" "github_push" {
  statement {
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"]
  }
  statement {
    # BatchGetImage and GetDownloadUrlForLayer let a main build read the
    # staging image when it copies it to prod.
    actions = [
      "ecr:BatchCheckLayerAvailability",
      "ecr:InitiateLayerUpload",
      "ecr:UploadLayerPart",
      "ecr:CompleteLayerUpload",
      "ecr:PutImage",
      "ecr:BatchGetImage",
      "ecr:GetDownloadUrlForLayer",
      "ecr:DescribeImageScanFindings",
    ]
    resources = ["arn:aws:ecr:${local.github_arn_prefix}:repository/${var.env}-*"]
  }
}

data "aws_iam_policy_document" "github_deploy" {
  statement {
    actions   = ["ecr:DescribeImageScanFindings"]
    resources = ["arn:aws:ecr:${local.github_arn_prefix}:repository/${var.env}-*"]
  }
  statement {
    actions   = ["ecs:RegisterTaskDefinition"]
    resources = ["*"]
  }
  statement {
    actions   = ["ecs:TagResource"]
    resources = ["*"]
    condition {
      test     = "StringEquals"
      variable = "ecs:CreateAction"
      values   = ["RegisterTaskDefinition", "RunTask"]
    }
  }
  statement {
    actions   = ["ecs:UpdateService", "ecs:DescribeServices"]
    resources = ["arn:aws:ecs:${local.github_arn_prefix}:service/${var.env}-cell/*"]
  }
  statement {
    actions   = ["ecs:RunTask"]
    resources = ["arn:aws:ecs:${local.github_arn_prefix}:task-definition/${var.env}-*-migrate:*"]
    condition {
      test     = "ArnEquals"
      variable = "ecs:cluster"
      values   = [local.github_cluster_arn]
    }
  }
  statement {
    actions   = ["ecs:DescribeTasks"]
    resources = ["arn:aws:ecs:${local.github_arn_prefix}:task/${var.env}-cell/*"]
  }
  statement {
    actions   = ["ec2:DescribeSubnets", "ec2:DescribeSecurityGroups"]
    resources = ["*"]
  }
  statement {
    actions = ["iam:PassRole"]
    resources = [
      "arn:aws:iam::${var.account_id}:role/cell-tasks/*",
      "arn:aws:iam::${var.account_id}:role/cell-ops/*",
      "arn:aws:iam::${var.account_id}:role/cell-exec/*",
    ]
    condition {
      test     = "StringEquals"
      variable = "iam:PassedToService"
      values   = ["ecs-tasks.amazonaws.com"]
    }
  }
}

data "aws_iam_policy_document" "github_ops" {
  statement {
    actions = ["ecs:RunTask"]
    resources = [
      "arn:aws:ecs:${local.github_arn_prefix}:task-definition/${var.env}-*-ops:*",
      "arn:aws:ecs:${local.github_arn_prefix}:task-definition/${var.env}-db-bootstrap-*:*",
    ]
    condition {
      test     = "ArnEquals"
      variable = "ecs:cluster"
      values   = [local.github_cluster_arn]
    }
  }
  statement {
    actions   = ["ecs:TagResource"]
    resources = ["*"]
    condition {
      test     = "StringEquals"
      variable = "ecs:CreateAction"
      values   = ["RunTask"]
    }
  }
  statement {
    actions   = ["ecs:DescribeTaskDefinition"]
    resources = ["*"]
  }
  statement {
    actions   = ["ecs:DescribeTasks"]
    resources = ["arn:aws:ecs:${local.github_arn_prefix}:task/${var.env}-cell/*"]
  }
  statement {
    actions   = ["ec2:DescribeSubnets", "ec2:DescribeSecurityGroups"]
    resources = ["*"]
  }
  statement {
    actions = ["iam:PassRole"]
    resources = [
      "arn:aws:iam::${var.account_id}:role/cell-ops/*",
      "arn:aws:iam::${var.account_id}:role/cell-exec/*",
    ]
    condition {
      test     = "StringEquals"
      variable = "iam:PassedToService"
      values   = ["ecs-tasks.amazonaws.com"]
    }
  }
}

# A plan refreshes every resource in the cell, so the plan role can read them all.
resource "aws_iam_role_policy_attachment" "github_plan_read_only" {
  role       = aws_iam_role.github["gha-plan-${var.env}"].name
  policy_arn = "arn:aws:iam::aws:policy/ReadOnlyAccess"
}

data "aws_iam_policy_document" "github_plan" {
  statement {
    actions   = ["s3:ListBucket"]
    resources = ["arn:aws:s3:::${var.account_id}-tfstate"]
  }
  statement {
    actions   = ["s3:GetObject"]
    resources = ["arn:aws:s3:::${var.account_id}-tfstate/*"]
  }
}

output "github_role_arns" {
  value = { for name, role in aws_iam_role.github : name => role.arn }
}
