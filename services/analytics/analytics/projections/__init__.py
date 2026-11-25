"""Projeções: aplicam cada evento nas visões do modelo de leitura."""

from analytics.projections import accounts, market, orders, planning, spending, strategy

# O que o Analytics consome, e a projeção que aplica cada tipo de mensagem.
HANDLERS = {
    "order.executed": orders.on_order_executed,
    "order.reversed": orders.on_order_reversed,
    "balance.updated": accounts.on_balance_updated,
    "transaction.recorded": spending.on_transaction_recorded,
    "market.price.updated": market.on_price_updated,
    "market.rate.updated": market.on_rate_updated,
    "salary.updated": planning.on_salary_updated,
    "loan.updated": planning.on_loan_updated,
    "market.history.updated": strategy.on_history_updated,
    "strategy.signal.raised": strategy.on_signal_raised,
    "strategy.signal.decided": strategy.on_signal_decided,
}

# Tipos que chegam o tempo todo (uma cotação por ativo a cada poucos segundos).
# A linha de log de cada mensagem processada sai em DEBUG, para não empurrar
# para fora do log rotacionado as linhas das ordens. Uma falha continua em WARNING.
QUIET = frozenset({"market.price.updated"})
