# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field


class Close(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    day: str = Field(..., pattern='^[0-9]{4}-[0-9]{2}-[0-9]{2}$')
    close: str = Field(
        ...,
        description='O preço de fechamento do dia (UTC). Decimal em texto.',
        pattern='^[0-9]+(\\.[0-9]{1,10})?$',
    )


class MarketHistoryUpdatedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    symbol: str = Field(
        ..., description='Código do ativo, por exemplo BTC.', pattern='^[A-Z0-9]{2,12}$'
    )
    currency: str = Field(..., pattern='^[A-Z]{3}$')
    source: str = Field(
        ...,
        description='De onde veio o histórico: binance ou simulated.',
        max_length=60,
        min_length=1,
    )
    through: str = Field(
        ...,
        description='O último dia do histórico: o dia fechado mais recente.',
        pattern='^[0-9]{4}-[0-9]{2}-[0-9]{2}$',
    )
    closes: list[Close] = Field(
        ...,
        description='Um fechamento por dia, do mais antigo para o mais novo.',
        max_length=5000,
        min_length=1,
    )
