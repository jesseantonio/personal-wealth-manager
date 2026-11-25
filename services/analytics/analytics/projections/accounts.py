"""Projeção das contas: como cada uma está agora e o saldo de fechamento de cada dia.

O balance.updated leva o estado inteiro da conta e a versão dela. A regra é
uma só, nas duas tabelas: fica o estado de maior versão. Um evento que chega
atrasado, ou duas vezes, não muda nada, e a ordem de chegada não importa.
"""

import logging

from sqlalchemy import Connection, text

from analytics import settings
from analytics.contracts.balance_updated_v1 import BalanceUpdatedV1
from analytics.messaging.envelope import Envelope

log = logging.getLogger(__name__)

_UPSERT_ACCOUNT = text(
    """
    INSERT INTO account_view AS v
           (account_id, name, institution, type, currency, profile_id, available, reserved,
            version, updated_at)
    VALUES (:account_id, :name, :institution, :type, :currency, :profile_id,
            CAST(:available AS numeric), CAST(:reserved AS numeric), :version, :updated_at)
    ON CONFLICT (account_id) DO UPDATE
       SET name = EXCLUDED.name, institution = EXCLUDED.institution, type = EXCLUDED.type,
           currency = EXCLUDED.currency, profile_id = EXCLUDED.profile_id,
           available = EXCLUDED.available,
           reserved = EXCLUDED.reserved, version = EXCLUDED.version,
           updated_at = EXCLUDED.updated_at
     WHERE v.version < EXCLUDED.version
    """
)

# O fechamento do dia é o estado de maior versão entre os eventos daquele dia.
_UPSERT_DAILY = text(
    f"""
    INSERT INTO account_balance_daily AS d (account_id, day, balance, version)
    VALUES (:account_id, {settings.local_day("updated_at")},
            CAST(:available AS numeric) + CAST(:reserved AS numeric), :version)
    ON CONFLICT (account_id, day) DO UPDATE
       SET balance = EXCLUDED.balance, version = EXCLUDED.version
     WHERE d.version < EXCLUDED.version
    """
)

# Cada versão entra uma vez, com o motivo: é dela que o histórico do patrimônio
# tira o dia de cada mudança de saldo (a 0007 explica a regra).
_INSERT_VERSION = text(
    f"""
    INSERT INTO account_balance_version (account_id, version, balance, reason, day)
    VALUES (:account_id, :version, CAST(:available AS numeric) + CAST(:reserved AS numeric),
            :reason, {settings.local_day("updated_at")})
    ON CONFLICT (account_id, version) DO NOTHING
    """
)


def on_balance_updated(conn: Connection, envelope: Envelope) -> None:
    """Aplica o estado da conta, se ele for mais novo que o já aplicado."""
    state = BalanceUpdatedV1.model_validate(envelope.payload)
    extra = envelope.log_extra() | {"accountId": str(state.account_id)}
    params = {
        "account_id": state.account_id,
        "name": state.name,
        "institution": state.institution,
        "type": state.type.value,
        "currency": state.currency,
        "profile_id": state.profile_id or settings.DEFAULT_PROFILE,
        "available": state.available,
        "reserved": state.reserved,
        "version": state.account_version,
        "reason": state.reason.value,
        "updated_at": state.updated_at,
        "tz": settings.REPORT_TIMEZONE,
    }

    # O dia é conferido sempre: um evento atrasado ainda pode ser o fechamento
    # de um dia anterior, mesmo sem ser mais o estado atual da conta.
    conn.execute(_UPSERT_DAILY, params)
    conn.execute(_INSERT_VERSION, params)
    if conn.execute(_UPSERT_ACCOUNT, params).rowcount == 0:
        log.info(
            "conta: versão %s chegou depois de uma mais nova; estado atual mantido",
            state.account_version,
            extra=extra,
        )
        return
    log.info(
        "conta atualizada: versão %s, disponível R$ %s, reservado R$ %s (%s)",
        state.account_version,
        state.available,
        state.reserved,
        state.reason.value,
        extra=extra,
    )
