# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Status(Enum):
    ordered = 'ordered'
    rejected = 'rejected'
    dismissed = 'dismissed'


class StrategySignalDecidedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    signal_id: UUID = Field(..., alias='signalId')
    plan_id: UUID = Field(..., alias='planId')
    profile_id: UUID = Field(..., alias='profileId')
    account_id: UUID = Field(..., alias='accountId')
    symbol: str = Field(..., pattern='^[A-Z0-9]{2,12}$')
    amount: str = Field(
        ...,
        description='O valor da compra, em reais. Decimal em texto.',
        pattern='^[0-9]{1,15}(\\.[0-9]{1,2})?$',
    )
    status: Status = Field(
        ...,
        description='ordered: aprovado, a ordem foi criada (orderId). rejected: aprovado, mas sem saldo: a ordem foi recusada (orderId). dismissed: dispensado, sem ordem.',
    )
    order_id: UUID | None = Field(
        None, alias='orderId', description='A ordem criada pela aprovação.'
    )
    decided_at: AwareDatetime = Field(..., alias='decidedAt')
