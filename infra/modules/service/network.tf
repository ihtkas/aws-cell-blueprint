resource "aws_security_group" "this" {
  name   = local.full_name
  vpc_id = var.vpc_id

  tags = merge(local.tags, { Name = local.full_name })
}

# count, not for_each: the ALB group ids are unknown until the ALBs exist.
resource "aws_vpc_security_group_ingress_rule" "from_alb" {
  count                        = length(var.alb_security_group_ids)
  tags                         = local.tags
  security_group_id            = aws_security_group.this.id
  referenced_security_group_id = var.alb_security_group_ids[count.index]
  ip_protocol                  = "tcp"
  from_port                    = var.port
  to_port                      = var.port
}

resource "aws_vpc_security_group_egress_rule" "alb_to_service" {
  count                        = length(var.alb_security_group_ids)
  tags                         = local.tags
  security_group_id            = var.alb_security_group_ids[count.index]
  referenced_security_group_id = aws_security_group.this.id
  ip_protocol                  = "tcp"
  from_port                    = var.port
  to_port                      = var.port
}

resource "aws_vpc_security_group_egress_rule" "https" {
  tags              = local.tags
  security_group_id = aws_security_group.this.id
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "tcp"
  from_port         = 443
  to_port           = 443
}

resource "aws_vpc_security_group_egress_rule" "to_db" {
  count                        = var.has_db ? 1 : 0
  tags                         = local.tags
  security_group_id            = aws_security_group.this.id
  referenced_security_group_id = var.db_security_group_id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
}

resource "aws_vpc_security_group_ingress_rule" "db_from_service" {
  count                        = var.has_db ? 1 : 0
  tags                         = local.tags
  security_group_id            = var.db_security_group_id
  referenced_security_group_id = aws_security_group.this.id
  ip_protocol                  = "tcp"
  from_port                    = 5432
  to_port                      = 5432
}
