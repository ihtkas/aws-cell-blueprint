variable "env" {
  type = string
}

variable "service" {
  type = string

  validation {
    condition     = fileexists("${path.module}/../../../services/${var.service}/service.json")
    error_message = "service must have a services/<service>/service.json."
  }
}

variable "ecr_keep_images" {
  type = number
}

variable "account_id" {
  type = string
}

variable "internal_domain" {
  type = string
}
