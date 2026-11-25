variable "aws_endpoint" {
  description = "Endpoint da AWS emulada (MiniStack)."
  type        = string
  default     = "http://ministack:4566"
}

variable "aws_region" {
  type    = string
  default = "us-east-1"
}

variable "notes_bucket" {
  description = "Bucket das notas de corretagem do Trading Engine."
  type        = string
  default     = "pwm-notes"
}

variable "db_host" {
  type    = string
  default = "postgres"
}

variable "db_port" {
  type    = number
  default = 5432
}

variable "db_name" {
  type    = string
  default = "pwm"
}

# Serviço => schema próprio no banco. Cada um ganha usuário e senha.
variable "db_services" {
  type = map(string)
  default = {
    core         = "core"
    collector    = "market"
    analytics    = "analytics"
    trading      = "trading"
    notification = "notification"
  }
}

variable "telegram_bot_token" {
  description = "Token do bot. Vazio = Notification registra os avisos no log."
  type        = string
  default     = ""
  sensitive   = true
}
