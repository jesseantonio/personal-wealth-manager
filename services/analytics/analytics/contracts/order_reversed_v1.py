# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Side(Enum):
    buy = 'buy'
    sell = 'sell'


class OrderReversedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    order_id: UUID = Field(..., alias='orderId')
    account_id: UUID = Field(..., alias='accountId')
    symbol: str = Field(
        ..., description='Código do ativo, por exemplo BTC.', pattern='^[A-Z0-9]{2,12}$'
    )
    side: Side = Field(..., description='Lado da ordem original.')
    quantity: str = Field(
        ...,
        description='Quantidade desfeita. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    original_price: str = Field(
        ...,
        alias='originalPrice',
        description='Preço da execução original, em reais. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    reversal_price: str = Field(
        ...,
        alias='reversalPrice',
        description='Preço do estorno, em reais. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    result: str = Field(
        ...,
        description='Resultado do estorno: positivo é ganho, negativo é perda. Decimal em texto, em reais.',
        pattern='^-?[0-9]+(\\.[0-9]{1,2})?$',
    )
    fee: str = Field(
        ...,
        description='Taxa cobrada pela corretora no estorno. Decimal em texto, em reais.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    exchange_order_id: str = Field(
        ..., alias='exchangeOrderId', max_length=64, min_length=1
    )
    reversed_at: AwareDatetime = Field(..., alias='reversedAt')
