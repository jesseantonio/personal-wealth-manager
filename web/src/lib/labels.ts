// Os nomes que a tela mostra para os códigos da API.
import type { FailureReason, OrderStatus } from "./api";

export const accountTypes: Record<string, string> = {
  checking: "Conta corrente",
  savings: "Poupança",
  brokerage: "Corretora",
  credit_card: "Cartão de crédito",
  fgts: "FGTS",
  pension: "Previdência",
  loan: "Financiamento",
};

export const loanSystems: Record<string, string> = { sac: "SAC", price: "Price" };

type Tone = "good" | "bad" | "warn" | "wait";

/** Cada estado da saga: o nome curto, a cor e o que ele quer dizer para o usuário. */
export const orderStatuses: Record<OrderStatus, { label: string; tone: Tone; meaning: string }> = {
  reserved: {
    label: "em andamento",
    tone: "warn",
    meaning: "O saldo (ou a quantidade) está reservado, e a corretora ainda não respondeu.",
  },
  executed: {
    label: "executada",
    tone: "good",
    meaning: "A corretora executou a ordem.",
  },
  compensated: {
    label: "não executada",
    tone: "bad",
    meaning: "A corretora não executou a ordem. O que estava reservado voltou para você.",
  },
  reversal_requested: {
    label: "desfazendo",
    tone: "warn",
    meaning:
      "A corretora executou depois do prazo, quando a reserva já tinha sido devolvida. A operação está sendo desfeita.",
  },
  reversed: {
    label: "desfeita",
    tone: "wait",
    meaning: "A execução chegou depois do prazo e foi desfeita na corretora. Seu saldo não mudou.",
  },
  rejected: {
    label: "recusada",
    tone: "wait",
    meaning: "Não havia saldo (ou quantidade) para a ordem. Nada foi reservado.",
  },
};

/**
 * De onde veio uma cotação, como a tela fala. "simulated" é o preço inventado
 * pela corretora, quando ela está sem as cotações reais (sem internet, ou nos
 * cenários de falha); "exchange-sim" é como as cotações antigas vinham marcadas.
 */
const quoteSources: Record<string, string> = {
  binance: "Binance",
  awesomeapi: "dólar comercial, AwesomeAPI",
  simulated: "preço simulado",
  "exchange-sim": "preço simulado",
};

export function quoteSource(source: string): string {
  return quoteSources[source] ?? source;
}

/** Se a cotação é de mercado, e não inventada pela corretora. */
export function isRealQuote(source: string): boolean {
  return source === "binance" || source === "awesomeapi";
}

export const failureReasons: Record<FailureReason, string> = {
  insufficient_funds: "saldo insuficiente",
  insufficient_position: "quantidade insuficiente",
  exchange_rejected: "a corretora recusou a ordem",
  exchange_unavailable: "a corretora não respondeu",
  expired: "o prazo venceu antes da execução",
  timeout: "o prazo venceu sem resposta",
  late_execution: "a execução chegou depois do prazo",
};
