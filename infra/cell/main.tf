terraform {
  required_version = "1.17.3"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "5.30.0"
    }
  }

  backend "s3" {
    region       = "ap-southeast-1"
    key          = "cell.tfstate"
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
      "cell:root"    = "cell"
      "cell:env"     = var.env
    }
  }
}

locals {
  catalog  = "${path.module}/../../services"
  services = { for f in fileset(local.catalog, "*/service.json") : dirname(f) => jsondecode(file("${local.catalog}/${f}")) }
  shared   = jsondecode(file("${local.catalog}/shared.json"))
}

module "cell" {
  source = "../modules/cell"
  env    = var.env

  account_id         = var.account_id
  vpc_cidr           = var.vpc_cidr
  public_hostname    = var.public_hostname
  internal_domain    = var.internal_domain
  cloudflare_zone_id = var.cloudflare_zone_id
  alert_email        = var.alert_email
  github_owner       = var.github_owner
  github_owner_id    = var.github_owner_id
  github_repo        = var.github_repo
  github_repo_id     = var.github_repo_id

  # desired_count is left out: cellctl sets it at deploy.
  services = {
    for name, s in local.services : name => merge(
      { for k, v in s : k => v if k != "envs" },
      { cpu = s.envs[var.env].cpu, memory = s.envs[var.env].memory },
    )
  }
  db_instances    = { for name, d in local.shared.db_instances : name => d.envs[var.env] }
  queues          = local.shared.queues
  ecr_keep_images = var.ecr_keep_images
}
