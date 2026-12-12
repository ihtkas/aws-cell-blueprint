variable "env" {
  type = string
}

variable "name" {
  type = string

  validation {
    condition     = length("${var.env}-${var.name}-int") <= 32
    error_message = "Target group name ${var.env}-${var.name}-int is longer than 32 characters."
  }
}

variable "port" {
  type = number
}

variable "vpc_id" {
  type = string
}

variable "listener_arn" {
  type = string
}

variable "priority" {
  type = number
}

variable "internal_domain" {
  type = string
}

variable "private_zone_id" {
  type = string
}

variable "alb_dns_name" {
  type = string
}

variable "alb_zone_id" {
  type = string
}
