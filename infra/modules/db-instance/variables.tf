variable "env" {
  type = string
}

variable "name" {
  type = string
}

variable "instance_class" {
  type = string
}

variable "allocated_storage" {
  type = number
}

variable "vpc_id" {
  type = string
}

variable "private_subnet_ids" {
  type = list(string)
}

variable "service_db_secret_arns" {
  type = list(string)

  validation {
    condition     = length(var.service_db_secret_arns) > 0
    error_message = "An instance needs at least one service database secret."
  }
}

variable "db_bootstrap_repository_arn" {
  type = string
}
