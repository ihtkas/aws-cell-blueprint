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
      project = "aws-cell-blueprint"
      env     = "staging"
    }
  }
}

module "cell" {
  source = "../../modules/cell"
  env    = "staging"

  account_id         = var.account_id
  vpc_cidr           = "10.10.0.0/16"
  public_hostname    = var.public_hostname
  internal_domain    = var.internal_domain
  cloudflare_zone_id = var.cloudflare_zone_id
  alert_email        = var.alert_email
  github_owner       = var.github_owner
  github_owner_id    = var.github_owner_id
  github_repo        = var.github_repo
  github_repo_id     = var.github_repo_id

  services = {
    orders = {
      cpu          = 256, memory = 512, port = 8080, priority = 10,
      public_paths = ["/orders", "/orders/*"], callers = ["billing"],
      db_instance  = "main"
    }
    billing = { cpu = 256, memory = 512, port = 8080, db_instance = "main" }
  }
  db_instances = { main = { instance_class = "db.t4g.micro", allocated_storage = 20 } }
  queues = {
    billing-events = { consumer = "billing", producers = ["orders"], visibility_timeout = 60 }
  }
  ecr_keep_images = 50
}
