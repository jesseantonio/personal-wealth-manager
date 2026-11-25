provider "aws" {
  region                      = var.aws_region
  access_key                  = "test"
  secret_key                  = "test"
  s3_use_path_style           = true
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    s3             = var.aws_endpoint
    secretsmanager = var.aws_endpoint
    sts            = var.aws_endpoint
  }
}

# --- S3: notas de corretagem ---

resource "aws_s3_bucket" "notes" {
  bucket        = var.notes_bucket
  force_destroy = true
}

# --- Banco: um usuário por serviço, senha só no Secrets Manager ---

resource "random_password" "db" {
  for_each = var.db_services
  length   = 32
  special  = false
}

resource "aws_secretsmanager_secret" "db" {
  for_each                = var.db_services
  name                    = "pwm/db/${each.key}"
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret_version" "db" {
  for_each  = var.db_services
  secret_id = aws_secretsmanager_secret.db[each.key].id
  secret_string = jsonencode({
    host     = var.db_host
    port     = var.db_port
    dbname   = var.db_name
    username = each.key
    password = random_password.db[each.key].result
    schema   = each.value
  })
}

# --- Claude: o token da assinatura (claude setup-token) ---
# O segredo nasce vazio: quem guarda o valor é o assistente, quando a pessoa
# conecta a assinatura pelo painel (ADR-032). O Terraform não o sobrescreve.

resource "aws_secretsmanager_secret" "claude" {
  name                    = "pwm/claude"
  recovery_window_in_days = 0
}

# --- Telegram: só existe se o token foi informado ---

resource "aws_secretsmanager_secret" "telegram" {
  count                   = var.telegram_bot_token == "" ? 0 : 1
  name                    = "pwm/telegram"
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret_version" "telegram" {
  count         = var.telegram_bot_token == "" ? 0 : 1
  secret_id     = aws_secretsmanager_secret.telegram[0].id
  secret_string = jsonencode({ bot_token = var.telegram_bot_token })
}
