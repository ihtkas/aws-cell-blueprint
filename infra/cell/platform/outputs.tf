output "cluster_name" {
  value = module.platform.cluster_name
}

output "public_alb_dns_name" {
  value = module.platform.public_alb_dns_name
}

output "internal_alb_dns_name" {
  value = module.platform.internal_alb_dns_name
}

output "nat_public_ip" {
  value = module.platform.nat_public_ip
}

output "alert_topic_arn" {
  value = module.platform.alert_topic_arn
}

output "github_role_arns" {
  value = module.platform.github_role_arns
}
