data "aws_vpc" "cell" {
  tags = { Name = "${var.env}-cell" }
}

data "aws_subnets" "private" {
  filter {
    name   = "vpc-id"
    values = [data.aws_vpc.cell.id]
  }
  tags = { "cell:tier" = "private" }
}

data "aws_ecs_cluster" "cell" {
  cluster_name = "${var.env}-cell"
}

data "aws_lb" "public" {
  name = "${var.env}-public"
}

data "aws_lb_listener" "public" {
  load_balancer_arn = data.aws_lb.public.arn
  port              = 443
}

data "aws_lb" "internal" {
  name = "${var.env}-internal"
}

data "aws_lb_listener" "internal" {
  load_balancer_arn = data.aws_lb.internal.arn
  port              = 443
}

data "aws_security_group" "public_alb" {
  vpc_id = data.aws_vpc.cell.id
  tags   = { Name = "${var.env}-public-alb" }
}

data "aws_security_group" "internal_alb" {
  vpc_id = data.aws_vpc.cell.id
  tags   = { Name = "${var.env}-internal-alb" }
}

data "aws_security_group" "db" {
  count  = local.db_instance == null ? 0 : 1
  vpc_id = data.aws_vpc.cell.id
  tags   = { Name = "${var.env}-db-${local.db_instance}" }
}

data "aws_route53_zone" "internal" {
  name         = var.internal_domain
  private_zone = true
  vpc_id       = data.aws_vpc.cell.id
}

data "aws_sns_topic" "alerts" {
  name = "${var.env}-alerts"
}
