# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class System(Enum):
    sac = 'sac'
    price = 'price'


class LoanUpdatedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    loan_id: UUID = Field(
        ...,
        alias='loanId',
        description='É também o id da conta do financiamento (tipo loan).',
    )
    version: int = Field(
        ...,
        description='Sobe a cada mudança do financiamento. Consumidores ignoram versões menores ou iguais à última aplicada.',
        ge=1,
    )
    name: str = Field(..., max_length=120, min_length=1)
    lender: str = Field(
        ...,
        description='Quem emprestou, por exemplo Caixa. Pode ser vazio.',
        max_length=120,
    )
    system: System = Field(
        ...,
        description='Sistema de amortização: SAC (amortização constante, parcela que cai) ou Price (parcela constante).',
    )
    annual_rate: str = Field(
        ...,
        alias='annualRate',
        description='Taxa de juros efetiva ao ano, em porcento, como no contrato ("8.47").',
        pattern='^[0-9]{1,2}(\\.[0-9]{1,4})?$',
    )
    monthly_fees: str = Field(
        ...,
        alias='monthlyFees',
        description='Seguros e taxa de administração somados, em reais por mês.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    outstanding: str = Field(
        ...,
        description='Saldo devedor na data asOf, em reais, como no demonstrativo.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    remaining_months: int = Field(
        ...,
        alias='remainingMonths',
        description='Parcelas que faltam a partir de nextDueDate. Zero quando o financiamento foi quitado.',
        ge=0,
        le=600,
    )
    next_due_date: str = Field(
        ...,
        alias='nextDueDate',
        description='Vencimento da próxima parcela (AAAA-MM-DD).',
        pattern='^[0-9]{4}-[0-9]{2}-[0-9]{2}$',
    )
    as_of: str = Field(
        ...,
        alias='asOf',
        description='Data do saldo devedor informado (AAAA-MM-DD).',
        pattern='^[0-9]{4}-[0-9]{2}-[0-9]{2}$',
    )
    original_amount: str | None = Field(
        None,
        alias='originalAmount',
        description='Valor financiado no contrato, em reais. Opcional, só informativo.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    updated_at: AwareDatetime = Field(..., alias='updatedAt')
