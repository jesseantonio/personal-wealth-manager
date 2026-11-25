terraform {
  required_version = "~> 1.17"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.73.0"
    }
    random = {
      source  = "hashicorp/random"
      version = "3.9.1"
    }
  }

  # O estado fica num volume do compose. `docker compose down -v` apaga tudo e
  # o próximo `up` recria o ambiente do zero.
  backend "local" {
    path = "/state/terraform.tfstate"
  }
}
