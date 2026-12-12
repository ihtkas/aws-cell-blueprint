variable "env" {
  type = string
}

variable "name" {
  type = string
}

variable "cpu" {
  type = number
}

variable "memory" {
  type = number
}

variable "port" {
  type = number
}

variable "cluster_arn" {
  type = string
}

variable "vpc_id" {
  type = string
}

variable "private_subnet_ids" {
  type = list(string)
}

variable "target_group_arns" {
  type = list(string)
}

variable "alb_security_group_ids" {
  type = list(string)
}

variable "secret_parts" {
  type = number

  validation {
    condition     = var.secret_parts >= 1
    error_message = "secret_parts must be at least 1."
  }
}

variable "db_security_group_id" {
  type = string
}

variable "ecr_keep_images" {
  type = number
}
