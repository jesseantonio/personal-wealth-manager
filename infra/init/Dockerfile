# syntax=docker/dockerfile:1
# Imagem do infra-init: Terraform, cliente do Postgres e AWS CLI.
# Contexto de build: raiz do repositório.

FROM hashicorp/terraform:1.17.2
RUN apk add --no-cache bash jq aws-cli postgresql18-client
WORKDIR /infra

COPY infra/terraform/ terraform/
# Baixa os providers no build, para o `docker compose up` não depender da internet.
RUN terraform -chdir=terraform init -input=false -no-color

COPY infra/postgres/ postgres/
COPY infra/init/init.sh init.sh
RUN chmod +x init.sh

ENTRYPOINT ["/infra/init.sh"]
CMD ["init"]
