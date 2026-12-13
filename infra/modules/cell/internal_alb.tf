locals {
  calling_services = toset(flatten([for s in var.services : s.callers]))
}

resource "aws_security_group" "internal_alb" {
  name   = "${var.env}-internal-alb"
  vpc_id = aws_vpc.this.id
  tags   = merge(local.tags.edge, { Name = "${var.env}-internal-alb" })
}

resource "aws_vpc_security_group_ingress_rule" "internal_alb_from_callers" {
  for_each                     = local.calling_services
  tags                         = local.tags.edge
  security_group_id            = aws_security_group.internal_alb.id
  referenced_security_group_id = module.service[each.key].security_group_id
  ip_protocol                  = "tcp"
  from_port                    = 443
  to_port                      = 443
}

resource "aws_lb" "internal" {
  tags                       = local.tags.edge
  name                       = "${var.env}-internal"
  load_balancer_type         = "application"
  internal                   = true
  security_groups            = [aws_security_group.internal_alb.id]
  subnets                    = aws_subnet.private[*].id
  drop_invalid_header_fields = true
}

# A public certificate, so it validates in the public Cloudflare zone of the
# parent domain even though the names resolve only in the private zone.
resource "aws_acm_certificate" "internal" {
  tags              = local.tags.edge
  domain_name       = "*.${var.internal_domain}"
  validation_method = "DNS"

  lifecycle {
    create_before_destroy = true
  }
}

resource "cloudflare_dns_record" "internal_validation" {
  for_each = {
    for o in aws_acm_certificate.internal.domain_validation_options : o.domain_name => o
  }
  zone_id = var.cloudflare_zone_id
  name    = trimsuffix(each.value.resource_record_name, ".")
  type    = each.value.resource_record_type
  content = trimsuffix(each.value.resource_record_value, ".")
  ttl     = 1
  proxied = false
}

resource "aws_acm_certificate_validation" "internal" {
  certificate_arn         = aws_acm_certificate.internal.arn
  validation_record_fqdns = [for r in cloudflare_dns_record.internal_validation : r.name]
}

resource "aws_lb_listener" "internal" {
  tags              = local.tags.edge
  load_balancer_arn = aws_lb.internal.arn
  port              = 443
  protocol          = "HTTPS"
  ssl_policy        = "ELBSecurityPolicy-TLS13-1-2-Res-PQ-2025-09"
  certificate_arn   = aws_acm_certificate_validation.internal.certificate_arn

  default_action {
    type = "fixed-response"
    fixed_response {
      content_type = "text/plain"
      status_code  = "404"
    }
  }
}

resource "aws_route53_zone" "internal" {
  tags = local.tags.edge
  name = var.internal_domain

  vpc {
    vpc_id = aws_vpc.this.id
  }
}
