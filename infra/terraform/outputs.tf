# Usado pelo infra-init para criar os usuários no Postgres com as mesmas
# senhas guardadas no Secrets Manager.
output "db_users" {
  sensitive = true
  value = {
    for svc, schema in var.db_services : svc => {
      schema   = schema
      password = random_password.db[svc].result
    }
  }
}

output "notes_bucket" {
  value = aws_s3_bucket.notes.bucket
}
