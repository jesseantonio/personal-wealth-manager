# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Type(Enum):
    checking = 'checking'
    savings = 'savings'
    brokerage = 'brokerage'
    fgts = 'fgts'
    pension = 'pension'
    credit_card = 'credit_card'
    loan = 'loan'


class Reason(Enum):
    account_opened = 'account_opened'
    transaction = 'transaction'
    transfer = 'transfer'
    snapshot = 'snapshot'
    order_reserved = 'order_reserved'
    order_executed = 'order_executed'
    order_compensated = 'order_compensated'
    profile_changed = 'profile_changed'


class BalanceUpdatedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    account_id: UUID = Field(..., alias='accountId')
    name: str = Field(..., max_length=120, min_length=1)
    institution: str = Field(
        ..., description='Banco ou corretora. Pode ser vazio.', max_length=120
    )
    type: Type
    currency: str = Field(..., pattern='^[A-Z]{3}$')
    available: str = Field(
        ...,
        description='Saldo disponível. Decimal em texto, em reais. Negativo é dívida (cartão de crédito).',
        pattern='^-?[0-9]+(\\.[0-9]{1,2})?$',
    )
    reserved: str = Field(
        ...,
        description='Saldo reservado por ordens de compra em andamento. Decimal em texto, em reais.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    profile_id: UUID | None = Field(
        None,
        alias='profileId',
        description='O perfil (a pessoa) a que a conta pertence (ADR-036). Sem o campo, o perfil Principal: 0193a1c4-0000-7000-8000-000000000001.',
    )
    account_version: int = Field(
        ...,
        alias='accountVersion',
        description='Versão da conta depois desta mudança. Consumidores ignoram versões menores ou iguais à última aplicada.',
        ge=1,
    )
    reason: Reason = Field(
        ...,
        description='O que mudou o saldo. profile_changed: a conta mudou de perfil (ADR-036), e o saldo ficou igual.',
    )
    updated_at: AwareDatetime = Field(..., alias='updatedAt')
