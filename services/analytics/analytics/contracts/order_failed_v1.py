# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Side(Enum):
    buy = 'buy'
    sell = 'sell'


class Reason(Enum):
    exchange_rejected = 'exchange_rejected'
    exchange_unavailable = 'exchange_unavailable'
    expired = 'expired'


class OrderFailedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    order_id: UUID = Field(..., alias='orderId')
    account_id: UUID = Field(..., alias='accountId')
    symbol: str = Field(
        ..., description='Código do ativo, por exemplo BTC.', pattern='^[A-Z0-9]{2,12}$'
    )
    side: Side
    reason: Reason
    detail: str | None = Field(None, max_length=500)
    attempts: int = Field(..., ge=1)
    failed_at: AwareDatetime = Field(..., alias='failedAt')
