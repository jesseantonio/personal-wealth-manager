"""Envelope das mensagens, validado contra os JSON Schemas de contracts/."""

import json
import os
import re
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import Any
from uuid import UUID

from jsonschema import Draft202012Validator
from jsonschema.exceptions import ValidationError

_SCHEMA_FILE = re.compile(r"^(?P<type>.+)\.v(?P<version>[0-9]+)\.schema\.json$")


class InvalidMessageError(Exception):
    """O envelope ou o payload não valida contra o schema."""


class UnknownTypeError(InvalidMessageError):
    """Não há schema em contracts/ para o par (type, version)."""


@dataclass(frozen=True)
class Envelope:
    message_id: UUID
    correlation_id: str
    type: str
    version: int
    occurred_at: datetime
    payload: dict[str, Any]
    subject: str

    def log_extra(self) -> dict[str, str]:
        """Campos que toda linha de log sobre a mensagem leva (use em `extra=`).

        É por eles que se segue uma ordem pelos logs de todos os serviços.
        """
        return {"correlationId": self.correlation_id, "messageId": str(self.message_id)}


def default_contracts_dir() -> Path:
    """CONTRACTS_DIR, ou a pasta contracts/ mais próxima acima deste arquivo."""
    configured = os.environ.get("CONTRACTS_DIR")
    if configured:
        return Path(configured)
    for parent in Path(__file__).resolve().parents:
        candidate = parent / "contracts"
        if (candidate / "envelope.schema.json").is_file():
            return candidate
    raise FileNotFoundError("pasta contracts/ não encontrada; defina CONTRACTS_DIR")


def _validator(schema: dict[str, Any]) -> Draft202012Validator:
    Draft202012Validator.check_schema(schema)
    return Draft202012Validator(schema, format_checker=Draft202012Validator.FORMAT_CHECKER)


class Registry:
    """Conhece os schemas e valida as mensagens."""

    def __init__(self, contracts_dir: Path | None = None) -> None:
        root = contracts_dir or default_contracts_dir()
        self._envelope = _validator(json.loads((root / "envelope.schema.json").read_text("utf-8")))
        self._messages: dict[tuple[str, int], Draft202012Validator] = {}
        self._kinds: dict[str, str] = {}

        for file in sorted((root / "messages").glob("*.schema.json")):
            match = _SCHEMA_FILE.match(file.name)
            if not match:
                raise ValueError(f"{file.name}: nome fora do padrão <type>.v<version>.schema.json")
            schema = json.loads(file.read_text("utf-8"))
            kind = schema.get("x-kind")
            if kind not in ("command", "event"):
                raise ValueError(f'{file.name}: "x-kind" deve ser "command" ou "event"')
            msg_type = match["type"]
            self._messages[(msg_type, int(match["version"]))] = _validator(schema)
            self._kinds[msg_type] = kind

    def subject(self, msg_type: str, version: int = 1) -> str:
        """Assunto NATS de uma versão do tipo: cmd.<type> para comandos, evt.<type>
        para eventos; da versão 2 em diante, com ".v<versão>" no fim (ADR-038),
        como em libs/go/envelope. O Analytics lê a v1 de todos os tipos."""
        kind = self._kinds.get(msg_type)
        if kind is None or (msg_type, version) not in self._messages:
            raise UnknownTypeError(f"{msg_type} v{version}")
        subject = ("cmd." if kind == "command" else "evt.") + msg_type
        return subject + (f".v{version}" if version > 1 else "")

    def stream(self, msg_type: str) -> str:
        """Stream do JetStream do tipo: CMD para comandos, EVT para eventos."""
        kind = self._kinds.get(msg_type)
        if kind is None:
            raise UnknownTypeError(msg_type)
        return "CMD" if kind == "command" else "EVT"

    def parse(self, data: bytes) -> Envelope:
        """Valida o envelope e o payload, e devolve o envelope."""
        try:
            doc = json.loads(data)
        except ValueError as exc:
            raise InvalidMessageError(f"JSON malformado: {exc}") from exc
        try:
            self._envelope.validate(doc)
        except ValidationError as exc:
            raise InvalidMessageError(f"envelope: {exc.message}") from exc

        msg_type, version = doc["type"], doc["version"]
        validator = self._messages.get((msg_type, version))
        if validator is None:
            raise UnknownTypeError(f"{msg_type} v{version}")
        try:
            validator.validate(doc["payload"])
        except ValidationError as exc:
            raise InvalidMessageError(f"payload de {msg_type} v{version}: {exc.message}") from exc

        return Envelope(
            message_id=UUID(doc["messageId"]),
            correlation_id=doc["correlationId"],
            type=msg_type,
            version=version,
            occurred_at=datetime.fromisoformat(doc["occurredAt"]),
            payload=doc["payload"],
            subject=self.subject(msg_type),
        )
