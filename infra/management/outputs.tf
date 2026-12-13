output "staging_account_id" {
  value = aws_organizations_account.staging.id
}

output "prod_account_id" {
  value = aws_organizations_account.prod.id
}
