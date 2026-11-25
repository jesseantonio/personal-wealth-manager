# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import BaseModel, ConfigDict, Field


class Side(Enum):
    buy = 'buy'
    sell = 'sell'


class OrderReversalRequestedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    order_id: UUID = Field(..., alias='orderId')
    account_id: UUID = Field(..., alias='accountId')
    symbol: str = Field(
        ..., description='Código do ativo, por exemplo BTC.', pattern='^[A-Z0-9]{2,12}$'
    )
    side: Side = Field(
        ..., description='Lado da ordem original. O estorno opera no lado oposto.'
    )
    quantity: str = Field(
        ...,
        description='Quantidade executada a desfazer. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
