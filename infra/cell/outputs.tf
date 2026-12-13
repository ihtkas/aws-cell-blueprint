output "cluster_name" {
  value = module.cell.cluster_name
}

output "public_alb_dns_name" {
  value = module.cell.public_alb_dns_name
}

output "internal_alb_dns_name" {
  value = module.cell.internal_alb_dns_name
}

output "nat_public_ip" {
  value = module.cell.nat_public_ip
}

output "alert_topic_arn" {
  value = module.cell.alert_topic_arn
}

output "github_role_arns" {
  value = module.cell.github_role_arns
}
