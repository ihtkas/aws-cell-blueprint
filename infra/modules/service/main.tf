terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_region" "current" {}

locals {
  full_name = "${var.env}-${var.name}"
  tags      = { "cell:service" = var.name }
}

resource "aws_ecr_repository" "this" {
  tags                 = local.tags
  name                 = local.full_name
  image_tag_mutability = "IMMUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }
}

resource "aws_ecr_lifecycle_policy" "this" {
  repository = aws_ecr_repository.this.name
  policy = jsonencode({
    rules = [{
      rulePriority = 1
      description  = "Keep the newest ${var.ecr_keep_images} images"
      selection = {
        tagStatus   = "any"
        countType   = "imageCountMoreThan"
        countNumber = var.ecr_keep_images
      }
      action = { type = "expire" }
    }]
  })
}

resource "aws_cloudwatch_log_group" "app" {
  tags              = local.tags
  name              = "/ecs/${local.full_name}"
  retention_in_days = 180
}

resource "aws_cloudwatch_log_group" "migrate" {
  count             = var.has_db ? 1 : 0
  tags              = local.tags
  name              = "/ecs/${local.full_name}-migrate"
  retention_in_days = 180
}

resource "aws_cloudwatch_log_group" "ops" {
  count             = var.has_db ? 1 : 0
  tags              = local.tags
  name              = "/ecs/${local.full_name}-ops"
  retention_in_days = 180
}

resource "aws_secretsmanager_secret" "app" {
  count = var.secret_parts
  tags  = local.tags
  name  = "${var.env}/apps/${var.name}-${count.index + 1}"
}

resource "aws_secretsmanager_secret" "db" {
  for_each = toset(var.has_db ? ["migration", "app", "ops"] : [])
  tags     = local.tags
  name     = "${var.env}/db/${var.name}/${each.key}"
}
