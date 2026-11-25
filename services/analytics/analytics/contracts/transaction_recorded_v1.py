# Gerado por scripts/gen-contracts.sh. Não edite à mão.

from __future__ import annotations

from enum import Enum
from uuid import UUID

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field


class Kind(Enum):
    income = 'income'
    expense = 'expense'
    transfer_in = 'transfer_in'
    transfer_out = 'transfer_out'


class TransactionRecordedV1(BaseModel):
    model_config = ConfigDict(
        extra='forbid',
        populate_by_name=True,
    )
    transaction_id: UUID = Field(..., alias='transactionId')
    account_id: UUID = Field(..., alias='accountId')
    kind: Kind = Field(
        ...,
        description='A direção vem daqui: income e transfer_in aumentam o saldo; expense e transfer_out diminuem.',
    )
    amount: str = Field(
        ...,
        description='Valor do lançamento, sempre positivo. Decimal em texto, em reais.',
        pattern='^[0-9]+(\\.[0-9]{1,2})?$',
    )
    category: str | None = Field(
        None, description='Só em receita e gasto.', max_length=60, min_length=1
    )
    description: str | None = Field(None, max_length=200)
    transfer_id: UUID | None = Field(
        None,
        alias='transferId',
        description='Só nas duas pontas de uma transferência: o mesmo id nas duas.',
    )
    occurred_on: str = Field(
        ...,
        alias='occurredOn',
        description='Data de negócio do lançamento (AAAA-MM-DD), informada por quem lançou.',
        pattern='^[0-9]{4}-[0-9]{2}-[0-9]{2}$',
    )
    account_version: int = Field(
        ...,
        alias='accountVersion',
        description='Versão da conta depois deste lançamento.',
        ge=1,
    )
    recorded_at: AwareDatetime = Field(..., alias='recordedAt')
