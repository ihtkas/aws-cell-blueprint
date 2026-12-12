terraform {
  required_version = "1.17.3"

  required_providers {
    cloudflare = {
      source  = "cloudflare/cloudflare"
      version = "5.30.0"
    }
  }

  backend "s3" {
    region       = "ap-southeast-1"
    key          = "cloudflare-zone.tfstate"
    use_lockfile = true
    encrypt      = true
  }
}

provider "cloudflare" {}
