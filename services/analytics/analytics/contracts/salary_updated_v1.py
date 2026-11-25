# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class SalaryUpdatedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    salary_id: UUID = Field(..., alias='salaryId')
    version: int = Field(
        ...,
        description='Sobe a cada mudança do salário. Consumidores ignoram versões menores ou iguais à última aplicada.',
        ge=1,
    )
    name: str = Field(
        ...,
        description='De onde vem o salário, por exemplo o nome da empresa.',
        max_length=120,
        min_length=1,
    )
    gross: str = Field(
        ...,
        description='Salário bruto mensal, em reais. É a base do depósito do FGTS.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    net: str = Field(
        ...,
        description='Salário líquido mensal, em reais: o que cai na conta.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    pay_day: int = Field(
        ...,
        alias='payDay',
        description='Dia do mês em que o salário é pago.',
        ge=1,
        le=31,
    )
    account_id: UUID | None = Field(
        None, alias='accountId', description='Conta em que o salário cai. Opcional.'
    )
    fgts: bool = Field(
        ...,
        description='Se o salário tem FGTS (carteira assinada): 8% do bruto por mês, mais o 13º.',
    )
    vacation_month: int | None = Field(
        None,
        alias='vacationMonth',
        description='Mês das férias, em que entra o terço de férias. Opcional.',
        ge=1,
        le=12,
    )
    profile_id: UUID | None = Field(
        None,
        alias='profileId',
        description='O perfil (a pessoa) a que o salário pertence (ADR-036). Sem o campo, o perfil Principal: 0193a1c4-0000-7000-8000-000000000001.',
    )
    active: bool = Field(..., description='Falso quando o salário foi encerrado.')
    updated_at: AwareDatetime = Field(..., alias='updatedAt')
