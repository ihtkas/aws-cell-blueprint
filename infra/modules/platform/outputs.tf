output "cluster_name" {
  value = aws_ecs_cluster.this.name
}

output "public_alb_dns_name" {
  value = aws_lb.public.dns_name
}

output "internal_alb_dns_name" {
  value = aws_lb.internal.dns_name
}

output "nat_public_ip" {
  value = aws_eip.nat.public_ip
}

output "alert_topic_arn" {
  value = aws_sns_topic.alerts.arn
}
