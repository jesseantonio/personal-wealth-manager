# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Mode(Enum):
    alert = 'alert'
    order = 'order'


class Status(Enum):
    alerted = 'alerted'
    pending = 'pending'


class StrategySignalRaisedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    signal_id: UUID = Field(..., alias='signalId')
    plan_id: UUID = Field(..., alias='planId')
    profile_id: UUID = Field(
        ...,
        alias='profileId',
        description='O perfil (a pessoa) do plano, pela conta (ADR-036).',
    )
    account_id: UUID = Field(
        ..., alias='accountId', description='A conta de corretora do plano.'
    )
    symbol: str = Field(..., pattern='^[A-Z0-9]{2,12}$')
    amount: str = Field(
        ...,
        description='O valor da compra, em reais. Decimal em texto.',
        pattern='^[0-9]{1,15}(\\.[0-9]{1,2})?$',
    )
    due_on: str = Field(
        ...,
        alias='dueOn',
        description='O dia da compra pelo calendário do plano.',
        pattern='^[0-9]{4}-[0-9]{2}-[0-9]{2}$',
    )
    mode: Mode = Field(
        ...,
        description='alert: só avisa. order: propõe a compra, que a pessoa aprova ou dispensa.',
    )
    status: Status = Field(
        ...,
        description='alerted: aviso, sem compra. pending: a compra espera a aprovação.',
    )
    raised_at: AwareDatetime = Field(..., alias='raisedAt')
