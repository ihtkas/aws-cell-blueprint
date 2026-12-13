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
    key          = "platform.tfstate"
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
      "cell:root"    = "cell/platform"
      "cell:env"     = var.env
    }
  }
}

module "platform" {
  source = "../../modules/platform"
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
}
