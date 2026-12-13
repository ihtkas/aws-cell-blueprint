terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  tags = { "cell:service" = var.name }
}

resource "aws_lb_target_group" "this" {
  tags                 = local.tags
  name                 = "${var.env}-${var.name}-int"
  target_type          = "ip"
  protocol             = "HTTP"
  port                 = var.port
  vpc_id               = var.vpc_id
  deregistration_delay = 30

  health_check {
    path    = "/healthz"
    matcher = "200"
  }
}

resource "aws_lb_listener_rule" "this" {
  tags         = local.tags
  listener_arn = var.listener_arn
  priority     = var.priority

  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.this.arn
  }

  condition {
    host_header {
      values = ["${var.name}.${var.internal_domain}"]
    }
  }
}

resource "aws_route53_record" "this" {
  zone_id = var.private_zone_id
  name    = "${var.name}.${var.internal_domain}"
  type    = "A"

  alias {
    name                   = var.alb_dns_name
    zone_id                = var.alb_zone_id
    evaluate_target_health = false
  }
}
