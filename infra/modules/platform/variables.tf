variable "env" {
  type = string
  validation {
    condition     = contains(["staging", "prod"], var.env)
    error_message = "env must be staging or prod."
  }
}

variable "account_id" {
  type = string
}

variable "vpc_cidr" {
  type = string
}

variable "public_hostname" {
  type = string
}

variable "internal_domain" {
  type = string
}

variable "cloudflare_zone_id" {
  type = string
}

variable "alert_email" {
  type = string
}

variable "github_owner" {
  type = string
}

variable "github_owner_id" {
  type = string
}

variable "github_repo" {
  type = string
}

variable "github_repo_id" {
  type = string
}
