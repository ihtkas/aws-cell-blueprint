locals {
  identifier = "${var.env}-${var.name}"
  bootstrap  = "${var.env}-db-bootstrap-${var.name}"
  tags       = { "cell:service" = "shared", "cell:component" = "db-${var.name}" }
}

resource "aws_kms_key" "db" {
  tags                    = local.tags
  description             = "RDS instance ${local.identifier}"
  enable_key_rotation     = true
  deletion_window_in_days = 30

  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_kms_alias" "db" {
  name          = "alias/${var.env}-db-${var.name}"
  target_key_id = aws_kms_key.db.key_id
}

resource "aws_db_parameter_group" "this" {
  tags   = local.tags
  name   = "${local.identifier}-postgres18"
  family = "postgres18"

  # All four are dynamic parameters.
  parameter {
    name         = "rds.force_ssl"
    value        = "1"
    apply_method = "immediate"
  }

  parameter {
    name         = "ssl_min_protocol_version"
    value        = "TLSv1.2"
    apply_method = "immediate"
  }

  # PostgreSQL 18 made this a list; these three are what the old value 1 meant.
  parameter {
    name         = "log_connections"
    value        = "receipt,authentication,authorization"
    apply_method = "immediate"
  }

  parameter {
    name         = "log_disconnections"
    value        = "1"
    apply_method = "immediate"
  }
}

resource "aws_db_subnet_group" "this" {
  tags       = local.tags
  name       = local.identifier
  subnet_ids = var.private_subnet_ids
}

resource "aws_security_group" "db" {
  name   = "${var.env}-db-${var.name}"
  vpc_id = var.vpc_id

  tags = merge(local.tags, { Name = "${var.env}-db-${var.name}" })
}

resource "aws_cloudwatch_log_group" "db" {
  tags              = local.tags
  name              = "/aws/rds/instance/${local.identifier}/postgresql"
  retention_in_days = 180
}

resource "aws_db_instance" "this" {
  tags           = local.tags
  identifier     = local.identifier
  engine         = "postgres"
  engine_version = "18.7"
  instance_class = var.instance_class

  allocated_storage = var.allocated_storage
  storage_type      = "gp3"
  storage_encrypted = true
  kms_key_id        = aws_kms_key.db.arn

  username                    = "postgres"
  manage_master_user_password = true

  db_subnet_group_name   = aws_db_subnet_group.this.name
  vpc_security_group_ids = [aws_security_group.db.id]
  publicly_accessible    = false
  parameter_group_name   = aws_db_parameter_group.this.name
  ca_cert_identifier     = "rds-ca-rsa2048-g1"

  multi_az                   = false
  backup_retention_period    = 7
  auto_minor_version_upgrade = false

  deletion_protection       = true
  skip_final_snapshot       = false
  final_snapshot_identifier = "${local.identifier}-final"
  copy_tags_to_snapshot     = true

  enabled_cloudwatch_logs_exports = ["postgresql"]

  # Otherwise RDS creates the log group itself, with no retention.
  depends_on = [aws_cloudwatch_log_group.db]

  lifecycle {
    prevent_destroy = true
  }
}

resource "aws_security_group" "bootstrap" {
  name   = local.bootstrap
  vpc_id = var.vpc_id

  tags = merge(local.tags, { Name = local.bootstrap })
}

resource "aws_vpc_security_group_egress_rule" "bootstrap_https" {
  tags              = local.tags
  security_group_id = aws_security_group.bootstrap.id
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_vpc_security_group_egress_rule" "bootstrap_db" {
  tags                         = local.tags
  security_group_id            = aws_security_group.bootstrap.id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
  referenced_security_group_id = aws_security_group.db.id
}

resource "aws_vpc_security_group_ingress_rule" "db_from_bootstrap" {
  tags                         = local.tags
  security_group_id            = aws_security_group.db.id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
  referenced_security_group_id = aws_security_group.bootstrap.id
}

resource "aws_cloudwatch_log_group" "bootstrap" {
  tags              = local.tags
  name              = "/ecs/${local.bootstrap}"
  retention_in_days = 180
}

data "aws_iam_policy_document" "ecs_tasks_assume" {
  statement {
    actions = ["sts:AssumeRole"]

    principals {
      type        = "Service"
      identifiers = ["ecs-tasks.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "bootstrap_exec" {
  tags               = local.tags
  name               = "${local.bootstrap}-exec"
  path               = "/cell-exec/"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_assume.json
}

data "aws_iam_policy_document" "bootstrap_exec" {
  statement {
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"]
  }

  statement {
    actions = [
      "ecr:BatchCheckLayerAvailability",
      "ecr:BatchGetImage",
      "ecr:GetDownloadUrlForLayer",
    ]
    resources = [var.db_bootstrap_repository_arn]
  }

  statement {
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.bootstrap.arn}:*"]
  }
}

resource "aws_iam_role_policy" "bootstrap_exec" {
  name   = "exec"
  role   = aws_iam_role.bootstrap_exec.id
  policy = data.aws_iam_policy_document.bootstrap_exec.json
}

resource "aws_iam_role" "bootstrap_task" {
  tags               = local.tags
  name               = "${local.bootstrap}-task"
  path               = "/cell-ops/"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_assume.json
}

# The master secret uses the AWS-managed Secrets Manager key, so no KMS rights.
data "aws_iam_policy_document" "bootstrap_task" {
  statement {
    actions   = ["rds:DescribeDBInstances"]
    resources = [aws_db_instance.this.arn]
  }

  statement {
    actions   = ["secretsmanager:GetSecretValue"]
    resources = [aws_db_instance.this.master_user_secret[0].secret_arn]
  }

  statement {
    actions = [
      "secretsmanager:GetSecretValue",
      "secretsmanager:PutSecretValue",
    ]
    resources = var.service_db_secret_arns
  }
}

resource "aws_iam_role_policy" "bootstrap_task" {
  name   = "task"
  role   = aws_iam_role.bootstrap_task.id
  policy = data.aws_iam_policy_document.bootstrap_task.json
}
