variable "env" {
  type = string
}

variable "name" {
  type = string

  validation {
    condition     = length("${var.env}-${var.name}-pub") <= 32
    error_message = "Target group name ${var.env}-${var.name}-pub is longer than 32 characters."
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

variable "paths" {
  type = list(string)
}
