# Plans the whole cell for each environment against mock providers, which
# catches wiring errors that validate can't: cycles, and count or for_each on
# values only known after apply.
mock_provider "aws" {
  mock_data "aws_availability_zones" {
    defaults = { names = ["ap-southeast-1a", "ap-southeast-1b", "ap-southeast-1c"] }
  }
  mock_data "aws_region" {
    defaults = { name = "ap-southeast-1", region = "ap-southeast-1" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
}

mock_provider "cloudflare" {
  mock_data "cloudflare_ip_ranges" {
    defaults = { ipv4_cidrs = ["173.245.48.0/20", "103.21.244.0/22"] }
  }
}

variables {
  account_id         = "111111111111"
  public_hostname    = "staging-api.example.com"
  internal_domain    = "internal.example.com"
  cloudflare_zone_id = "0123456789abcdef0123456789abcdef"
  alert_email        = "alerts@example.com"
  github_owner       = "example-org"
  github_owner_id    = "1000001"
  github_repo        = "example-app"
  github_repo_id     = "2000002"
}

# The real provider knows the validation records' names at plan; a mock
# doesn't, so they are given here.
override_resource {
  target          = module.cell.aws_acm_certificate.public
  override_during = plan
  values = {
    arn = "arn:aws:acm:ap-southeast-1:111111111111:certificate/public"
    domain_validation_options = [{
      domain_name           = "staging-api.example.com"
      resource_record_name  = "_a.staging-api.example.com."
      resource_record_type  = "CNAME"
      resource_record_value = "_b.acm-validations.aws."
    }]
  }
}

override_resource {
  target          = module.cell.aws_acm_certificate.internal
  override_during = plan
  values = {
    arn = "arn:aws:acm:ap-southeast-1:111111111111:certificate/internal"
    domain_validation_options = [{
      domain_name           = "*.internal.example.com"
      resource_record_name  = "_c.internal.example.com."
      resource_record_type  = "CNAME"
      resource_record_value = "_d.acm-validations.aws."
    }]
  }
}

run "staging" {
  command = plan
  variables {
    env             = "staging"
    vpc_cidr        = "10.10.0.0/16"
    ecr_keep_images = 50
  }
}

run "prod" {
  command = plan
  variables {
    env             = "prod"
    vpc_cidr        = "10.20.0.0/16"
    ecr_keep_images = 100
  }
}
