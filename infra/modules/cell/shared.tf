locals {
  tags = {
    for c in ["network", "edge", "cluster", "ci"] : c => { "cell:service" = "shared", "cell:component" = c }
  }
}

resource "aws_ecs_cluster" "this" {
  tags = local.tags.cluster
  name = "${var.env}-cell"
}

resource "aws_sns_topic" "alerts" {
  tags = local.tags.cluster
  name = "${var.env}-alerts"
}

resource "aws_sns_topic_subscription" "alerts_email" {
  topic_arn = aws_sns_topic.alerts.arn
  protocol  = "email"
  endpoint  = var.alert_email
}

resource "aws_ecr_repository" "db_bootstrap" {
  count                = length(var.db_instances) > 0 ? 1 : 0
  tags                 = local.tags.cluster
  name                 = "${var.env}-db-bootstrap"
  image_tag_mutability = "IMMUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }
}

resource "aws_ecr_lifecycle_policy" "db_bootstrap" {
  count      = length(aws_ecr_repository.db_bootstrap)
  repository = aws_ecr_repository.db_bootstrap[0].name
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
