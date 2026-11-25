"""Configuração do Analytics que não é de conexão."""

import os

# Fuso em que um instante vira data de negócio: uma compra às 22h de Brasília
# é do mesmo dia, e não do dia seguinte (o de UTC). Vale para o histórico
# diário do patrimônio.
REPORT_TIMEZONE = os.environ.get("REPORT_TIMEZONE") or "America/Sao_Paulo"

# O perfil Principal (ADR-036): o de um evento sem `profileId` e o de uma
# leitura sem o cabeçalho X-Profile-Id. É o mesmo id da migração 00004 do Core.
DEFAULT_PROFILE = "0193a1c4-0000-7000-8000-000000000001"


def local_day(param: str) -> str:
    """Trecho de SQL: o parâmetro :<param> (um instante) como data no fuso :tz."""
    return f"(CAST(:{param} AS timestamptz) AT TIME ZONE :tz)::date"
