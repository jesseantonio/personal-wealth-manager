"""Projeção dos salários e dos financiamentos, a base das projeções (ADR-029).

Como o balance.updated, o salary.updated e o loan.updated levam o estado
inteiro e uma versão: fica o de maior versão. Um evento atrasado, ou repetido,
não muda nada, e a ordem de chegada não importa.
"""

import logging

from sqlalchemy import Connection, text

from analytics import settings
from analytics.contracts.loan_updated_v1 import LoanUpdatedV1
from analytics.contracts.salary_updated_v1 import SalaryUpdatedV1
from analytics.messaging.envelope import Envelope

log = logging.getLogger(__name__)

_UPSERT_SALARY = text(
    """
    INSERT INTO salary_view AS v
           (salary_id, name, gross, net, pay_day, account_id, fgts, vacation_month,
            profile_id, active, version, updated_at)
    VALUES (:salary_id, :name, CAST(:gross AS numeric), CAST(:net AS numeric), :pay_day,
            :account_id, :fgts, :vacation_month, :profile_id, :active, :version, :updated_at)
    ON CONFLICT (salary_id) DO UPDATE
       SET name = EXCLUDED.name, gross = EXCLUDED.gross, net = EXCLUDED.net,
           pay_day = EXCLUDED.pay_day, account_id = EXCLUDED.account_id, fgts = EXCLUDED.fgts,
           vacation_month = EXCLUDED.vacation_month, profile_id = EXCLUDED.profile_id,
           active = EXCLUDED.active,
           version = EXCLUDED.version, updated_at = EXCLUDED.updated_at
     WHERE v.version < EXCLUDED.version
    """
)

_UPSERT_LOAN = text(
    """
    INSERT INTO loan_view AS v
           (loan_id, name, lender, system, annual_rate, monthly_fees, original_amount,
            outstanding, remaining_months, next_due_date, as_of, version, updated_at)
    VALUES (:loan_id, :name, :lender, :system, CAST(:annual_rate AS numeric),
            CAST(:monthly_fees AS numeric), CAST(:original_amount AS numeric),
            CAST(:outstanding AS numeric), :remaining_months, CAST(:next_due_date AS date),
            CAST(:as_of AS date), :version, :updated_at)
    ON CONFLICT (loan_id) DO UPDATE
       SET name = EXCLUDED.name, lender = EXCLUDED.lender, system = EXCLUDED.system,
           annual_rate = EXCLUDED.annual_rate, monthly_fees = EXCLUDED.monthly_fees,
           original_amount = EXCLUDED.original_amount, outstanding = EXCLUDED.outstanding,
           remaining_months = EXCLUDED.remaining_months, next_due_date = EXCLUDED.next_due_date,
           as_of = EXCLUDED.as_of, version = EXCLUDED.version, updated_at = EXCLUDED.updated_at
     WHERE v.version < EXCLUDED.version
    """
)


def on_salary_updated(conn: Connection, envelope: Envelope) -> None:
    """Aplica o estado do salário, se ele for mais novo que o já aplicado."""
    state = SalaryUpdatedV1.model_validate(envelope.payload)
    extra = envelope.log_extra() | {"salaryId": str(state.salary_id)}
    applied = conn.execute(
        _UPSERT_SALARY,
        {
            "salary_id": state.salary_id,
            "name": state.name,
            "gross": state.gross,
            "net": state.net,
            "pay_day": state.pay_day,
            "account_id": state.account_id,
            "fgts": state.fgts,
            "vacation_month": state.vacation_month,
            "profile_id": state.profile_id or settings.DEFAULT_PROFILE,
            "active": state.active,
            "version": state.version,
            "updated_at": state.updated_at,
        },
    ).rowcount
    if not applied:
        log.info("salário: versão %s chegou depois de uma mais nova", state.version, extra=extra)
        return
    log.info(
        "salário atualizado: versão %s, líquido R$ %s, %s",
        state.version,
        state.net,
        "ativo" if state.active else "encerrado",
        extra=extra,
    )


def on_loan_updated(conn: Connection, envelope: Envelope) -> None:
    """Aplica o estado do financiamento, se ele for mais novo que o já aplicado."""
    state = LoanUpdatedV1.model_validate(envelope.payload)
    extra = envelope.log_extra() | {"loanId": str(state.loan_id)}
    applied = conn.execute(
        _UPSERT_LOAN,
        {
            "loan_id": state.loan_id,
            "name": state.name,
            "lender": state.lender,
            "system": state.system.value,
            "annual_rate": state.annual_rate,
            "monthly_fees": state.monthly_fees,
            "original_amount": state.original_amount,
            "outstanding": state.outstanding,
            "remaining_months": state.remaining_months,
            "next_due_date": state.next_due_date,
            "as_of": state.as_of,
            "version": state.version,
            "updated_at": state.updated_at,
        },
    ).rowcount
    if not applied:
        log.info("financiamento: versão %s chegou depois", state.version, extra=extra)
        return
    log.info(
        "financiamento atualizado: versão %s, saldo devedor R$ %s em %s",
        state.version,
        state.outstanding,
        state.as_of,
        extra=extra,
    )
