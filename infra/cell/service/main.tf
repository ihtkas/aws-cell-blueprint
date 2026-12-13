terraform {
  required_version = "1.17.3"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }

  # key is service/<svc>.tfstate, passed at init.
  backend "s3" {
    region       = "ap-southeast-1"
    use_lockfile = true
    encrypt      = true
  }
}

provider "aws" {
  region              = "ap-southeast-1"
  allowed_account_ids = [var.account_id]

  default_tags {
    tags = {
      "cell:project" = "aws-cell-blueprint"
      "cell:root"    = "cell/service"
      "cell:env"     = var.env
    }
  }
}

data "aws_region" "current" {}

locals {
  catalog      = "${path.module}/../../../services"
  services     = { for f in fileset(local.catalog, "*/service.json") : dirname(f) => jsondecode(file("${local.catalog}/${f}")) }
  service      = local.services[var.service]
  queues       = jsondecode(file("${local.catalog}/shared.json")).queues
  public_paths = lookup(local.service, "public_paths", [])
  callers      = lookup(local.service, "callers", [])
  db_instance  = lookup(local.service, "db_instance", null)
  calls_others = contains(flatten([for s in local.services : lookup(s, "callers", [])]), var.service)
}
