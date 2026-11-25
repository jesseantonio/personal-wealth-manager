"""Ambiente do Alembic. A conexão vem de analytics.db.migrate."""

from alembic import context

connection = context.config.attributes["connection"]

# A tabela de versão (alembic_version) fica no schema do serviço, pelo search_path.
context.configure(connection=connection, target_metadata=None)

with context.begin_transaction():
    context.run_migrations()
