terraform {
  required_version = "1.17.3"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }

  # key is data/<instance>.tfstate, passed at init.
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
      "cell:root"    = "cell/data"
      "cell:env"     = var.env
    }
  }
}

data "aws_region" "current" {}

locals {
  catalog  = "${path.module}/../../../services"
  services = { for f in fileset(local.catalog, "*/service.json") : dirname(f) => jsondecode(file("${local.catalog}/${f}")) }
  instance = jsondecode(file("${local.catalog}/shared.json")).db_instances[var.instance].envs[var.env]
}

data "aws_vpc" "cell" {
  tags = { Name = "${var.env}-cell" }
}

data "aws_subnets" "private" {
  filter {
    name   = "vpc-id"
    values = [data.aws_vpc.cell.id]
  }
  tags = { "cell:tier" = "private" }
}

data "aws_ecr_repository" "db_bootstrap" {
  name = "${var.env}-db-bootstrap"
}

module "db_instance" {
  source = "../../modules/db-instance"

  env                = var.env
  name               = var.instance
  instance_class     = local.instance.instance_class
  allocated_storage  = local.instance.allocated_storage
  vpc_id             = data.aws_vpc.cell.id
  private_subnet_ids = data.aws_subnets.private.ids
  # Built from the secret names, which live in the service states.
  service_db_secret_arns = [
    for name, s in local.services :
    "arn:aws:secretsmanager:${data.aws_region.current.region}:${var.account_id}:secret:${var.env}/db/${name}/*"
    if lookup(s, "db_instance", null) == var.instance
  ]
  db_bootstrap_repository_arn = data.aws_ecr_repository.db_bootstrap.arn
}
