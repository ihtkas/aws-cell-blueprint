# AWS accepts these only once it has seen the keys on a resource, so they are
# applied after the first cell apply (infra/README.md, step 7).
resource "aws_ce_cost_allocation_tag" "cell" {
  for_each = toset(["cell:env", "cell:service", "cell:component"])

  tag_key = each.key
  status  = "Active"
}

resource "aws_budgets_budget" "member" {
  for_each = {
    staging = aws_organizations_account.staging.id
    prod    = aws_organizations_account.prod.id
  }

  name         = "${each.key}-monthly"
  budget_type  = "COST"
  limit_amount = var.monthly_budget_usd
  limit_unit   = "USD"
  time_unit    = "MONTHLY"

  cost_filter {
    name   = "LinkedAccount"
    values = [each.value]
  }

  notification {
    comparison_operator        = "GREATER_THAN"
    threshold                  = 100
    threshold_type             = "PERCENTAGE"
    notification_type          = "ACTUAL"
    subscriber_email_addresses = [var.alert_email]
  }
}

resource "aws_ce_anomaly_monitor" "services" {
  name              = "cell-services"
  monitor_type      = "DIMENSIONAL"
  monitor_dimension = "SERVICE"
}

resource "aws_ce_anomaly_subscription" "email" {
  name             = "cell-anomalies"
  frequency        = "DAILY"
  monitor_arn_list = [aws_ce_anomaly_monitor.services.arn]

  subscriber {
    type    = "EMAIL"
    address = var.alert_email
  }

  threshold_expression {
    dimension {
      key           = "ANOMALY_TOTAL_IMPACT_ABSOLUTE"
      match_options = ["GREATER_THAN_OR_EQUAL"]
      values        = ["10"]
    }
  }
}

# Report-only: no enforced_for, so it never blocks a tagging call.
resource "aws_organizations_policy" "cell_tags" {
  name = "cell-tags"
  type = "TAG_POLICY"
  content = jsonencode({
    tags = {
      "cell:env" = {
        tag_key                 = { "@@assign" = "cell:env" }
        tag_value               = { "@@assign" = ["staging", "prod"] }
        report_required_tag_for = { "@@assign" = local.tag_policy_resources }
      }
      "cell:service" = {
        tag_key                 = { "@@assign" = "cell:service" }
        report_required_tag_for = { "@@assign" = local.tag_policy_resources }
      }
      "cell:component" = {
        tag_key = { "@@assign" = "cell:component" }
      }
    }
  })
}

resource "aws_organizations_policy_attachment" "cell_tags" {
  policy_id = aws_organizations_policy.cell_tags.id
  target_id = aws_organizations_organization.this.roots[0].id
}

locals {
  tag_policy_resources = [
    "ec2:ALL_SUPPORTED",
    "ecr:ALL_SUPPORTED",
    "ecs:ALL_SUPPORTED",
    "kms:ALL_SUPPORTED",
    "rds:ALL_SUPPORTED",
    "secretsmanager:ALL_SUPPORTED",
    "sns:ALL_SUPPORTED",
    "sqs:ALL_SUPPORTED",
  ]
}
