# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class MarketPriceUpdatedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    symbol: str = Field(
        ..., description='Código do ativo, por exemplo BTC.', pattern='^[A-Z0-9]{2,12}$'
    )
    price: str = Field(
        ...,
        description='Preço de uma unidade do ativo. Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )
    currency: str = Field(..., pattern='^[A-Z]{3}$')
    source: str = Field(
        ...,
        description='De onde veio a cotação, por exemplo exchange-sim.',
        max_length=60,
        min_length=1,
    )
    quoted_at: AwareDatetime = Field(
        ...,
        alias='quotedAt',
        description='Quando a fonte deu esse preço. É por ele que se decide qual cotação é a mais recente.',
    )
