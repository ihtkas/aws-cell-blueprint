data "cloudflare_ip_ranges" "this" {}

resource "aws_ec2_managed_prefix_list" "cloudflare" {
  tags           = local.tags.edge
  name           = "${var.env}-cloudflare"
  address_family = "IPv4"
  max_entries    = length(data.cloudflare_ip_ranges.this.ipv4_cidrs)

  dynamic "entry" {
    for_each = data.cloudflare_ip_ranges.this.ipv4_cidrs
    content {
      cidr = entry.value
    }
  }
}

resource "aws_security_group" "public_alb" {
  name   = "${var.env}-public-alb"
  vpc_id = aws_vpc.this.id
  tags   = merge(local.tags.edge, { Name = "${var.env}-public-alb" })
}

resource "aws_vpc_security_group_ingress_rule" "public_alb_from_cloudflare" {
  tags              = local.tags.edge
  security_group_id = aws_security_group.public_alb.id
  prefix_list_id    = aws_ec2_managed_prefix_list.cloudflare.id
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
}

resource "aws_lb" "public" {
  tags                       = local.tags.edge
  name                       = "${var.env}-public"
  load_balancer_type         = "application"
  internal                   = false
  security_groups            = [aws_security_group.public_alb.id]
  subnets                    = aws_subnet.public[*].id
  drop_invalid_header_fields = true
}

resource "aws_acm_certificate" "public" {
  tags              = local.tags.edge
  domain_name       = var.public_hostname
  validation_method = "DNS"

  lifecycle {
    create_before_destroy = true
  }
}

resource "cloudflare_dns_record" "public_validation" {
  for_each = {
    for o in aws_acm_certificate.public.domain_validation_options : o.domain_name => o
  }
  zone_id = var.cloudflare_zone_id
  name    = trimsuffix(each.value.resource_record_name, ".")
  type    = each.value.resource_record_type
  content = trimsuffix(each.value.resource_record_value, ".")
  ttl     = 1
  proxied = false
}

resource "aws_acm_certificate_validation" "public" {
  certificate_arn         = aws_acm_certificate.public.arn
  validation_record_fqdns = [for r in cloudflare_dns_record.public_validation : r.name]
}

resource "aws_lb_listener" "public" {
  tags              = local.tags.edge
  load_balancer_arn = aws_lb.public.arn
  port              = 443
  protocol          = "HTTPS"
  ssl_policy        = "ELBSecurityPolicy-TLS13-1-2-Res-PQ-2025-09"
  certificate_arn   = aws_acm_certificate_validation.public.certificate_arn

  default_action {
    type = "fixed-response"
    fixed_response {
      content_type = "text/plain"
      status_code  = "404"
    }
  }
}

resource "cloudflare_dns_record" "public" {
  zone_id = var.cloudflare_zone_id
  name    = var.public_hostname
  type    = "CNAME"
  content = aws_lb.public.dns_name
  ttl     = 1
  proxied = true
}
