module "service" {
  source   = "../service"
  for_each = var.services

  env                = var.env
  name               = each.key
  cpu                = each.value.cpu
  memory             = each.value.memory
  port               = each.value.port
  cluster_arn        = aws_ecs_cluster.this.arn
  vpc_id             = aws_vpc.this.id
  private_subnet_ids = aws_subnet.private[*].id
  target_group_arns = concat(
    [for k, r in module.public_routes : r.target_group_arn if k == each.key],
    [for k, r in module.internal_routes : r.target_group_arn if k == each.key],
  )
  alb_security_group_ids = concat(
    length(each.value.public_paths) > 0 ? [aws_security_group.public_alb.id] : [],
    length(each.value.callers) > 0 ? [aws_security_group.internal_alb.id] : [],
  )
  secret_parts         = each.value.secret_parts
  has_db               = each.value.db_instance != null
  db_security_group_id = each.value.db_instance == null ? null : module.db_instance[each.value.db_instance].security_group_id
  ecr_keep_images      = var.ecr_keep_images
}

module "public_routes" {
  source   = "../public-routes"
  for_each = { for k, s in var.services : k => s if length(s.public_paths) > 0 }

  env          = var.env
  name         = each.key
  port         = each.value.port
  vpc_id       = aws_vpc.this.id
  listener_arn = aws_lb_listener.public.arn
  priority     = each.value.priority
  paths        = each.value.public_paths
}

module "internal_routes" {
  source   = "../internal-routes"
  for_each = { for k, s in var.services : k => s if length(s.callers) > 0 }

  env             = var.env
  name            = each.key
  port            = each.value.port
  vpc_id          = aws_vpc.this.id
  listener_arn    = aws_lb_listener.internal.arn
  priority        = each.value.priority
  internal_domain = var.internal_domain
  private_zone_id = aws_route53_zone.internal.zone_id
  alb_dns_name    = aws_lb.internal.dns_name
  alb_zone_id     = aws_lb.internal.zone_id
}

module "db_instance" {
  source   = "../db-instance"
  for_each = var.db_instances

  env                = var.env
  name               = each.key
  instance_class     = each.value.instance_class
  allocated_storage  = each.value.allocated_storage
  vpc_id             = aws_vpc.this.id
  private_subnet_ids = aws_subnet.private[*].id
  # Built from the secret names, not read from module.service, which already
  # depends on this module for the database security group.
  service_db_secret_arns = [
    for k, s in var.services :
    "arn:aws:secretsmanager:${data.aws_region.current.region}:${var.account_id}:secret:${var.env}/db/${k}/*"
    if s.db_instance == each.key
  ]
  db_bootstrap_repository_arn = aws_ecr_repository.db_bootstrap[0].arn
}

module "queue" {
  source   = "../queue"
  for_each = var.queues

  env                      = var.env
  name                     = each.key
  consumer                 = each.value.consumer
  consumer_task_role_name  = module.service[each.value.consumer].task_role_name
  producer_task_role_names = [for p in each.value.producers : module.service[p].task_role_name]
  visibility_timeout       = each.value.visibility_timeout
  alarm_topic_arn          = aws_sns_topic.alerts.arn
}
