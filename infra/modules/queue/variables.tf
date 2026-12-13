variable "env" {
  type = string
}

variable "name" {
  type = string
}

variable "consumer" {
  type = string
}

variable "consumer_task_role_name" {
  type = string
}

variable "producer_task_role_names" {
  type = list(string)
}

variable "visibility_timeout" {
  type = number
}

variable "alarm_topic_arn" {
  type = string
}
