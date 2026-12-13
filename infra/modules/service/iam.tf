data "aws_iam_policy_document" "ecs_tasks_trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["ecs-tasks.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "exec" {
  tags               = local.tags
  name               = "${local.full_name}-exec"
  path               = "/cell-exec/"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_trust.json
}

data "aws_iam_policy_document" "exec" {
  statement {
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"]
  }

  statement {
    actions = [
      "ecr:BatchGetImage",
      "ecr:GetDownloadUrlForLayer",
      "ecr:BatchCheckLayerAvailability",
    ]
    resources = [aws_ecr_repository.this.arn]
  }

  statement {
    actions = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = [
      for arn in concat(
        [aws_cloudwatch_log_group.app.arn],
        aws_cloudwatch_log_group.migrate[*].arn,
        aws_cloudwatch_log_group.ops[*].arn,
      ) : "${arn}:*"
    ]
  }
}

resource "aws_iam_role_policy" "exec" {
  name   = "exec"
  role   = aws_iam_role.exec.id
  policy = data.aws_iam_policy_document.exec.json
}

resource "aws_iam_role" "task" {
  tags               = local.tags
  name               = "${local.full_name}-task"
  path               = "/cell-tasks/"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_trust.json
}

data "aws_iam_policy_document" "task" {
  statement {
    actions = ["secretsmanager:GetSecretValue"]
    resources = concat(
      aws_secretsmanager_secret.app[*].arn,
      var.has_db ? [aws_secretsmanager_secret.db["app"].arn] : [],
    )
  }

  # BatchGetSecretValue takes no resource; GetSecretValue above limits what it returns.
  statement {
    actions   = ["secretsmanager:BatchGetSecretValue"]
    resources = ["*"]
  }
}

resource "aws_iam_role_policy" "task" {
  name   = "secrets"
  role   = aws_iam_role.task.id
  policy = data.aws_iam_policy_document.task.json
}

resource "aws_iam_role" "migrate_task" {
  count              = var.has_db ? 1 : 0
  tags               = local.tags
  name               = "${local.full_name}-migrate-task"
  path               = "/cell-tasks/"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_trust.json
}

data "aws_iam_policy_document" "migrate_task" {
  count = var.has_db ? 1 : 0

  statement {
    actions   = ["secretsmanager:GetSecretValue"]
    resources = [aws_secretsmanager_secret.db["migration"].arn]
  }
}

resource "aws_iam_role_policy" "migrate_task" {
  count  = var.has_db ? 1 : 0
  name   = "secrets"
  role   = aws_iam_role.migrate_task[0].id
  policy = data.aws_iam_policy_document.migrate_task[0].json
}

resource "aws_iam_role" "ops_task" {
  count              = var.has_db ? 1 : 0
  tags               = local.tags
  name               = "${local.full_name}-ops-task"
  path               = "/cell-ops/"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_trust.json
}

data "aws_iam_policy_document" "ops_task" {
  count = var.has_db ? 1 : 0

  statement {
    actions   = ["secretsmanager:GetSecretValue"]
    resources = [aws_secretsmanager_secret.db["ops"].arn]
  }
}

resource "aws_iam_role_policy" "ops_task" {
  count  = var.has_db ? 1 : 0
  name   = "secrets"
  role   = aws_iam_role.ops_task[0].id
  policy = data.aws_iam_policy_document.ops_task[0].json
}
