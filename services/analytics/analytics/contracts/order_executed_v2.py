# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Side(Enum):
    buy = 'buy'
    sell = 'sell'


class OrderExecutedV2(BaseModel):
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
    quantity: str = Field(
        ...,
        description='Quantidade executada. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    price: str = Field(
        ...,
        description='Preço unitário executado, em reais. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    amount: str = Field(
        ...,
        description='Valor bruto da execução (quantidade x preço). Decimal em texto, em reais.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    fee: str = Field(
        ...,
        description='Taxa cobrada pela corretora. Decimal em texto, em reais.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    currency: str = Field(
        ..., description='Moeda dos valores: BRL.', pattern='^[A-Z]{3}$'
    )
    total: str = Field(
        ...,
        description='O que a ordem movimentou na conta, com a taxa: amount + fee na compra (o que saiu do saldo), amount - fee na venda (o que entrou). Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    exchange_order_id: str = Field(
        ..., alias='exchangeOrderId', max_length=64, min_length=1
    )
    note_key: str | None = Field(
        None,
        alias='noteKey',
        description='Chave da nota de corretagem no S3.',
        max_length=256,
        min_length=1,
    )
    executed_at: AwareDatetime = Field(..., alias='executedAt')
