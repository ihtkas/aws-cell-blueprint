# Plans each service for each environment against a mock provider, with the
# platform's and the data layer's resources mocked where the root looks them up.
mock_provider "aws" {
  mock_data "aws_region" {
    defaults = { name = "ap-southeast-1", region = "ap-southeast-1" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_data "aws_vpc" {
    defaults = { id = "vpc-0123456789abcdef0" }
  }
  mock_data "aws_subnets" {
    defaults = { ids = ["subnet-0123456789abcdef0", "subnet-0123456789abcdef1"] }
  }
  mock_data "aws_ecs_cluster" {
    defaults = { arn = "arn:aws:ecs:ap-southeast-1:111111111111:cluster/staging-cell" }
  }
  mock_data "aws_lb" {
    defaults = {
      arn      = "arn:aws:elasticloadbalancing:ap-southeast-1:111111111111:loadbalancer/app/staging/0123456789abcdef"
      dns_name = "internal-staging-internal-123456789.ap-southeast-1.elb.amazonaws.com"
      zone_id  = "Z1LMS91P8CMLE5"
    }
  }
  mock_data "aws_lb_listener" {
    defaults = { arn = "arn:aws:elasticloadbalancing:ap-southeast-1:111111111111:listener/app/staging/0123456789abcdef/0123456789abcdef" }
  }
  mock_data "aws_security_group" {
    defaults = { id = "sg-0123456789abcdef0" }
  }
  mock_data "aws_route53_zone" {
    defaults = { zone_id = "Z0123456789ABCDEFGHIJ" }
  }
  mock_data "aws_sns_topic" {
    defaults = { arn = "arn:aws:sns:ap-southeast-1:111111111111:staging-alerts" }
  }
}

variables {
  account_id      = "111111111111"
  internal_domain = "internal.example.com"
}

run "orders_staging" {
  command = plan
  variables {
    env             = "staging"
    service         = "orders"
    ecr_keep_images = 50
  }

  assert {
    condition     = keys(aws_iam_role_policy.send) == ["billing-events"] && length(module.queue) == 0
    error_message = "orders sends to billing-events and owns no queue."
  }

  assert {
    condition     = length(aws_vpc_security_group_ingress_rule.internal_alb_from_service) == 0
    error_message = "orders calls no service."
  }
}

run "orders_prod" {
  command = plan
  variables {
    env             = "prod"
    service         = "orders"
    ecr_keep_images = 100
  }
}

run "billing_staging" {
  command = plan
  variables {
    env             = "staging"
    service         = "billing"
    ecr_keep_images = 50
  }

  assert {
    condition     = contains(keys(module.queue), "billing-events") && length(aws_iam_role_policy.send) == 0
    error_message = "billing owns billing-events and sends to no queue."
  }

  assert {
    condition     = length(aws_vpc_security_group_ingress_rule.internal_alb_from_service) == 1
    error_message = "billing calls orders through the internal ALB."
  }
}

run "billing_prod" {
  command = plan
  variables {
    env             = "prod"
    service         = "billing"
    ecr_keep_images = 100
  }
}
