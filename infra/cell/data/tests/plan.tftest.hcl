# Plans an instance for each environment against a mock provider, with the
# platform's resources mocked where the root looks them up.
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
  mock_data "aws_ecr_repository" {
    defaults = { arn = "arn:aws:ecr:ap-southeast-1:111111111111:repository/staging-db-bootstrap" }
  }
}

variables {
  account_id = "111111111111"
  instance   = "main"
}

run "staging" {
  command = plan
  variables {
    env = "staging"
  }
}

run "prod" {
  command = plan
  variables {
    env = "prod"
  }
}
