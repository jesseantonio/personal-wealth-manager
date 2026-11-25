"""Projeção dos lançamentos: receitas e gastos somados por mês, categoria e conta.

A conta separa os gastos de cada perfil (ADR-036): os de um perfil são os das
contas dele.

Cada lançamento também fica em transaction_view, com a data de negócio, para o
histórico do patrimônio (ADR-034).

É uma soma, e não um estado: cada lançamento entra uma única vez, o que a
inbox garante. Por isso a versão da conta não decide nada aqui: um lançamento
que chega depois de outro mais novo ainda precisa ser somado.
"""

import logging

from sqlalchemy import Connection, text

from analytics.contracts.transaction_recorded_v1 import Kind, TransactionRecordedV1
from analytics.messaging.envelope import Envelope

log = logging.getLogger(__name__)

# O mês vem da data de negócio do lançamento, informada por quem lançou.
_ADD = text(
    """
    INSERT INTO spending_monthly AS s (month, kind, category, account_id, total, entries)
    VALUES (date_trunc('month', CAST(:occurred_on AS date))::date, :kind, :category,
            :account_id, CAST(:amount AS numeric), 1)
    ON CONFLICT (month, kind, category, account_id) DO UPDATE
       SET total = s.total + EXCLUDED.total, entries = s.entries + 1
    """
)


# Todo lançamento, transferência inclusive: é a data de negócio da versão de
# saldo que ele gerou, para o histórico do patrimônio.
_RECORD = text(
    """
    INSERT INTO transaction_view (transaction_id, account_id, account_version, occurred_on)
    VALUES (:transaction_id, :account_id, :account_version, CAST(:occurred_on AS date))
    ON CONFLICT (transaction_id) DO NOTHING
    """
)


def on_transaction_recorded(conn: Connection, envelope: Envelope) -> None:
    """Guarda a data do lançamento e soma a receita ou o gasto no mês e na categoria dele."""
    entry = TransactionRecordedV1.model_validate(envelope.payload)
    extra = envelope.log_extra() | {"accountId": str(entry.account_id)}
    conn.execute(
        _RECORD,
        {
            "transaction_id": entry.transaction_id,
            "account_id": entry.account_id,
            "account_version": entry.account_version,
            "occurred_on": entry.occurred_on,
        },
    )
    if entry.kind not in (Kind.income, Kind.expense):
        # Transferência entre contas do próprio usuário não é gasto nem receita.
        log.info("lançamento de transferência; fora dos gastos por categoria", extra=extra)
        return

    conn.execute(
        _ADD,
        {
            "occurred_on": entry.occurred_on,
            "kind": entry.kind.value,
            "category": entry.category,
            "account_id": entry.account_id,
            "amount": entry.amount,
        },
    )
    log.info(
        "gastos por categoria: %s de R$ %s em %s (%s)",
        "receita" if entry.kind is Kind.income else "gasto",
        entry.amount,
        entry.category,
        entry.occurred_on[:7],
        extra=extra,
    )
