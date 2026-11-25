# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Side(Enum):
    buy = 'buy'
    sell = 'sell'


class Reason(Enum):
    execution_failed = 'execution_failed'
    timeout = 'timeout'


class OrderCompensatedV1(BaseModel):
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
    released_amount: str | None = Field(
        None,
        alias='releasedAmount',
        description='Compra: valor devolvido ao saldo disponível. Decimal em texto, em reais.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    released_quantity: str | None = Field(
        None,
        alias='releasedQuantity',
        description='Venda: quantidade devolvida à posição. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    account_version: int = Field(
        ...,
        alias='accountVersion',
        description='Versão da conta depois desta mudança. Consumidores ignoram versões menores ou iguais à última aplicada.',
        ge=1,
    )
    compensated_at: AwareDatetime = Field(..., alias='compensatedAt')
