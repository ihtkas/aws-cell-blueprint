output "security_group_id" {
  value = aws_security_group.db.id
}

output "address" {
  value = aws_db_instance.this.address
}

output "identifier" {
  value = aws_db_instance.this.identifier
}
