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

variable "ecr_keep_images" {
  type = number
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

variable "services" {
  type = map(object({
    cpu          = number
    memory       = number
    port         = number
    priority     = optional(number)
    public_paths = optional(list(string), [])
    callers      = optional(list(string), [])
    db_instance  = optional(string)
    secret_parts = optional(number, 1)
  }))

  validation {
    condition = alltrue(flatten([
      for s in var.services : [for c in s.callers : contains(keys(var.services), c)]
    ]))
    error_message = "Every caller must be a key of services."
  }

  validation {
    condition = alltrue([
      for s in var.services : s.db_instance == null || contains(keys(var.db_instances), s.db_instance)
    ])
    error_message = "Every db_instance must be a key of db_instances."
  }

  validation {
    condition = alltrue([
      for s in var.services : s.priority != null || (length(s.public_paths) == 0 && length(s.callers) == 0)
    ])
    error_message = "A service with public_paths or callers must set priority."
  }

  validation {
    condition     = alltrue([for k in keys(var.services) : can(regex("^[a-z][a-z0-9-]{1,19}$", k))])
    error_message = "Every service name must match ^[a-z][a-z0-9-]{1,19}$."
  }

  validation {
    condition = (
      length(distinct([for s in var.services : s.priority if s.priority != null])) ==
      length([for s in var.services : s.priority if s.priority != null])
    )
    error_message = "Service priorities must be unique."
  }
}

variable "db_instances" {
  type = map(object({
    instance_class    = string
    allocated_storage = number
  }))

  validation {
    condition     = alltrue([for k in keys(var.db_instances) : can(regex("^[a-z][a-z0-9-]{1,19}$", k))])
    error_message = "Every db_instances name must match ^[a-z][a-z0-9-]{1,19}$."
  }
}

variable "queues" {
  type = map(object({
    consumer           = string
    producers          = list(string)
    visibility_timeout = number
  }))

  validation {
    condition = alltrue([
      for q in var.queues : alltrue([for s in concat([q.consumer], q.producers) : contains(keys(var.services), s)])
    ])
    error_message = "Every queue consumer and producer must be a key of services."
  }
}
