# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Side(Enum):
    buy = 'buy'
    sell = 'sell'


class OrderExecutionRequestedV1(BaseModel):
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
    amount: str | None = Field(
        None,
        description='Compra: valor a gastar. Decimal em texto, em reais.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    quantity: str | None = Field(
        None,
        description='Venda: quantidade do ativo a vender. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    expires_at: AwareDatetime = Field(
        ...,
        alias='expiresAt',
        description='Prazo da ordem. Depois dele o Core compensa, e o Trading Engine não deve mais executar.',
    )
