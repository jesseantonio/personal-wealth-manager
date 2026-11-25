# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Index(Enum):
    cdi = 'cdi'
    ipca = 'ipca'


class Source(Enum):
    fixture = 'fixture'
    bcb = 'bcb'


class MarketRateUpdatedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    index: Index
    month: str = Field(
        ...,
        description='O mês a que a taxa se refere (AAAA-MM).',
        pattern='^[0-9]{4}-(0[1-9]|1[0-2])$',
    )
    rate: str = Field(
        ...,
        description='A taxa acumulada no mês, em porcento ("1.02" é 1,02%). Decimal em texto. Pode ser negativa (deflação).',
        pattern='^-?[0-9]+(\\.[0-9]{1,6})?$',
    )
    source: Source = Field(
        ...,
        description='fixture: dados fixos que vêm com o serviço. bcb: Banco Central.',
    )
    collected_at: AwareDatetime = Field(..., alias='collectedAt')
