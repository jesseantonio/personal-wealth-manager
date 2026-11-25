"""Banco do Analytics: engine e migrações (Alembic) do schema do serviço."""

from pathlib import Path

from alembic import command
from alembic.config import Config
from sqlalchemy import URL, Engine, create_engine

# Pool pequeno de propósito: cada conexão do Postgres é um processo de 5 a 10 MB.
POOL_SIZE = 3


def open_engine(url: str | URL, search_path: str | None = None) -> Engine:
    """Abre o engine. O schema vem do search_path do usuário do serviço.

    Com `search_path`, toda conexão usa esse schema (útil em testes).
    """
    # Sem prazo, uma tentativa de conexão com o banco fora do ar poderia travar.
    connect_args: dict[str, object] = {"connect_timeout": 3}
    if search_path:
        connect_args["options"] = f"-csearch_path={search_path}"
    return create_engine(
        url,
        pool_size=POOL_SIZE,
        max_overflow=0,
        pool_pre_ping=True,
        connect_args=connect_args,
    )


def migrate(engine: Engine) -> None:
    """Aplica as migrações pendentes no schema atual."""
    cfg = Config()
    cfg.set_main_option("script_location", str(Path(__file__).parent / "migrations"))
    with engine.begin() as conn:
        cfg.attributes["connection"] = conn
        command.upgrade(cfg, "head")
