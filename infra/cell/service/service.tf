module "service" {
  source = "../../modules/service"

  env                = var.env
  name               = var.service
  cpu                = local.service.envs[var.env].cpu
  memory             = local.service.envs[var.env].memory
  port               = local.service.port
  cluster_arn        = data.aws_ecs_cluster.cell.arn
  vpc_id             = data.aws_vpc.cell.id
  private_subnet_ids = data.aws_subnets.private.ids
  target_group_arns = concat(
    module.public_routes[*].target_group_arn,
    module.internal_routes[*].target_group_arn,
  )
  alb_security_group_ids = concat(
    length(local.public_paths) > 0 ? [data.aws_security_group.public_alb.id] : [],
    length(local.callers) > 0 ? [data.aws_security_group.internal_alb.id] : [],
  )
  secret_parts         = lookup(local.service, "secret_parts", 1)
  has_db               = local.db_instance != null
  db_security_group_id = one(data.aws_security_group.db[*].id)
  ecr_keep_images      = var.ecr_keep_images
}

module "public_routes" {
  source = "../../modules/public-routes"
  count  = length(local.public_paths) > 0 ? 1 : 0

  env          = var.env
  name         = var.service
  port         = local.service.port
  vpc_id       = data.aws_vpc.cell.id
  listener_arn = data.aws_lb_listener.public.arn
  priority     = local.service.priority
  paths        = local.public_paths
}

module "internal_routes" {
  source = "../../modules/internal-routes"
  count  = length(local.callers) > 0 ? 1 : 0

  env             = var.env
  name            = var.service
  port            = local.service.port
  vpc_id          = data.aws_vpc.cell.id
  listener_arn    = data.aws_lb_listener.internal.arn
  priority        = local.service.priority
  internal_domain = var.internal_domain
  private_zone_id = data.aws_route53_zone.internal.zone_id
  alb_dns_name    = data.aws_lb.internal.dns_name
  alb_zone_id     = data.aws_lb.internal.zone_id
}

# The internal ALB lets in the services that call through it. Their egress
# to it is the service module's 443 to anywhere.
resource "aws_vpc_security_group_ingress_rule" "internal_alb_from_service" {
  count                        = local.calls_others ? 1 : 0
  tags                         = { "cell:service" = var.service }
  security_group_id            = data.aws_security_group.internal_alb.id
  referenced_security_group_id = module.service.security_group_id
  ip_protocol                  = "tcp"
  from_port                    = 443
  to_port                      = 443
}

module "queue" {
  source   = "../../modules/queue"
  for_each = { for name, q in local.queues : name => q if q.consumer == var.service }

  env                     = var.env
  name                    = each.key
  consumer                = var.service
  consumer_task_role_name = module.service.task_role_name
  visibility_timeout      = each.value.visibility_timeout
  alarm_topic_arn         = data.aws_sns_topic.alerts.arn
}

# By the ARN built from the queue's name, so this state doesn't depend on
# the consumer's.
data "aws_iam_policy_document" "send" {
  for_each = toset([for name, q in local.queues : name if contains(q.producers, var.service)])

  statement {
    actions   = ["sqs:SendMessage"]
    resources = ["arn:aws:sqs:${data.aws_region.current.region}:${var.account_id}:${var.env}-${each.key}"]
  }
}

resource "aws_iam_role_policy" "send" {
  for_each = data.aws_iam_policy_document.send

  name   = "sqs-${var.env}-${each.key}-send"
  role   = module.service.task_role_name
  policy = each.value.json
}
