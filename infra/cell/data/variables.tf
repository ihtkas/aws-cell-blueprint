variable "env" {
  type = string
}

variable "instance" {
  type = string

  validation {
    condition     = can(jsondecode(file("${path.module}/../../../services/shared.json")).db_instances[var.instance].envs[var.env])
    error_message = "instance must be a key of db_instances in services/shared.json, with values for env."
  }
}

variable "account_id" {
  type = string
}
