// As consultas das telas (TanStack Query).
//
// As chaves começam por "core" ou "analytics", como os dois lados do CQRS: o
// cadastro e as ordens são lidos do Core, na hora; os resumos vêm do
// Analytics, que os monta pelos eventos e pode estar um instante atrás.
import { keepPreviousData, useQuery } from "@tanstack/react-query";

import {
  type Account,
  type AccountSummary,
  type AssistantStatus,
  type Conversation,
  api,
  ApiError,
  type Asset,
  type Holdings,
  type Loan,
  type LoanSummary,
  type MonthlySpending,
  type HoldingsHistory,
  type NetWorth,
  type Order,
  orderPoll,
  type Backtest,
  type DcaPlan,
  type DcaSignal,
  type Price,
  type StrategyHistory,
  type StrategySignals,
  type ProfileList,
  type Projection,
  type Rate,
  type SalaryList,
  type Subscription,
  type Transaction,
} from "./api";

/** De quanto em quanto tempo os resumos que dependem de preço são relidos. */
const marketRefresh = 10_000;

/** De quanto em quanto tempo um resumo que falhou é tentado de novo. */
const retryDown = 5_000;

/**
 * O intervalo de releitura de um resumo do Analytics. Um resumo que falhou (o
 * Analytics está fora do ar) é tentado de novo de tempos em tempos: quando o
 * serviço volta, a tela se conserta sozinha, sem recarregar a página.
 */
function summaryRefresh(whenFine: number | false = false) {
  return (query: { state: { status: string; error: unknown } }) => {
    if (query.state.status !== "error") return whenFine;
    // Um pedido recusado (4xx) não melhora sozinho: só a queda do serviço é tentada de novo.
    const error = query.state.error;
    return error instanceof ApiError && error.status >= 400 && error.status < 500 ? false : retryDown;
  };
}

/** O item escolhido de uma lista de contas, ou o primeiro enquanto nada foi escolhido. */
export function pick<T extends { accountId: string }>(list: T[], accountId: string): T | undefined {
  return list.find((item) => item.accountId === accountId) ?? list[0];
}

export function useProfiles() {
  return useQuery({
    queryKey: ["core", "profiles"],
    queryFn: () => api.get<ProfileList>("/api/profiles"),
    staleTime: 60_000,
  });
}

export function useAccounts() {
  return useQuery({
    queryKey: ["core", "accounts"],
    queryFn: () => api.get<{ accounts: Account[] }>("/api/accounts").then((r) => r.accounts),
  });
}

export function useAssets() {
  return useQuery({
    queryKey: ["core", "assets"],
    queryFn: () => api.get<{ assets: Asset[] }>("/api/assets").then((r) => r.assets),
    staleTime: Infinity,
  });
}

const ordersKey = ["core", "orders"] as const;

/** Quantas ordens a lista busca. Cada tela mostra as primeiras de que precisa. */
const ordersFetched = 50;

/** As limit ordens mais recentes. Todas as telas dividem a mesma consulta. */
export function useOrders(limit: number) {
  return useQuery({
    queryKey: ordersKey,
    queryFn: () =>
      api.get<{ orders: Order[] }>(`/api/orders?limit=${ordersFetched}`).then((r) => r.orders),
    select: (orders) => orders.slice(0, limit),
    // Enquanto houver ordem que ainda pode mudar, a lista é relida para mostrar o desfecho.
    refetchInterval: (query) => {
      const waits = (query.state.data ?? []).map((order) => orderPoll(order, 1_000)).filter((wait) => wait !== false);
      return waits.length > 0 ? Math.min(...waits) : false;
    },
  });
}

/** Uma ordem, relida até a saga dela terminar (a API de ordens é assíncrona). */
export function useOrder(id: string) {
  return useQuery({
    queryKey: ["core", "order", id],
    queryFn: () => api.get<Order>(`/api/orders/${id}`),
    refetchInterval: (query) => (query.state.data ? orderPoll(query.state.data, 500) : 500),
  });
}

export function useTransactions(accountId: string | null) {
  return useQuery({
    queryKey: ["core", "transactions", accountId],
    queryFn: () =>
      api
        .get<{ transactions: Transaction[] }>(`/api/accounts/${accountId}/transactions?limit=200`)
        .then((r) => r.transactions),
    enabled: accountId !== null,
  });
}

export function useSubscriptions() {
  return useQuery({
    queryKey: ["core", "subscriptions"],
    queryFn: () =>
      api.get<{ subscriptions: Subscription[]; monthlyTotal: string }>("/api/subscriptions"),
  });
}

export const accountSummariesKey = ["analytics", "accounts"] as const;

export function fetchAccountSummaries() {
  return api.get<{ accounts: AccountSummary[]; total: string }>("/api/analytics/accounts");
}

export function useAccountSummaries() {
  return useQuery({
    queryKey: accountSummariesKey,
    queryFn: fetchAccountSummaries,
    refetchInterval: summaryRefresh(),
  });
}

export function useHoldings() {
  return useQuery({
    queryKey: ["analytics", "holdings"],
    queryFn: () => api.get<Holdings>("/api/analytics/holdings"),
    refetchInterval: summaryRefresh(marketRefresh),
  });
}

/** O patrimônio agora e o histórico dele a partir do dia from (ou todo o histórico). */
/**
 * A carteira hora a hora (ADR-035): o gráfico de Investimentos de uma carteira
 * com menos de dois dias. Só é buscada quando a tela vai usar.
 */
export function useHoldingsHistory(enabled: boolean) {
  return useQuery({
    queryKey: ["analytics", "holdings-history"],
    queryFn: () => api.get<HoldingsHistory>("/api/analytics/holdings/history"),
    enabled,
    refetchInterval: summaryRefresh(marketRefresh),
  });
}

export function useNetWorth(from?: string) {
  return useQuery({
    queryKey: ["analytics", "net-worth", from ?? "tudo"],
    queryFn: () => api.get<NetWorth>(`/api/analytics/net-worth${from ? `?from=${from}` : ""}`),
    // Ao trocar de período, o gráfico anterior fica na tela até o novo chegar.
    placeholderData: keepPreviousData,
    refetchInterval: summaryRefresh(marketRefresh),
  });
}

export function useSpending(month: string) {
  return useQuery({
    queryKey: ["analytics", "spending", month],
    queryFn: () => api.get<MonthlySpending>(`/api/analytics/spending?month=${month}`),
    refetchInterval: summaryRefresh(),
  });
}

export function usePrices() {
  return useQuery({
    queryKey: ["analytics", "prices"],
    queryFn: () => api.get<{ prices: Price[] }>("/api/analytics/prices").then((r) => r.prices),
    refetchInterval: summaryRefresh(marketRefresh),
  });
}

export function useRates() {
  return useQuery({
    queryKey: ["analytics", "rates"],
    queryFn: () => api.get<{ rates: Rate[] }>("/api/analytics/rates").then((r) => r.rates),
    staleTime: 60 * 60 * 1000,
    refetchInterval: summaryRefresh(),
  });
}

/** A última cotação do dólar em reais, que vem com as cotações dos ativos. */
export function useUsdRate() {
  const prices = usePrices();
  return prices.data?.find((price) => price.symbol === "USD");
}

export function useSalaries() {
  return useQuery({ queryKey: ["core", "salaries"], queryFn: () => api.get<SalaryList>("/api/salaries") });
}

export function useLoans() {
  return useQuery({
    queryKey: ["core", "loans"],
    queryFn: () => api.get<{ loans: Loan[] }>("/api/loans").then((r) => r.loans),
  });
}

/** Os financiamentos com a próxima parcela e a quitação, pela tabela do Analytics. */
export function useLoanSummaries() {
  return useQuery({
    queryKey: ["analytics", "loans"],
    queryFn: () => api.get<{ loans: LoanSummary[]; outstanding: string }>("/api/analytics/loans"),
    refetchInterval: summaryRefresh(),
  });
}

export interface ProjectionParams {
  months: number;
  /** Gastos por mês, no formato da API; vazio usa a média dos últimos meses. */
  expenses: string;
  cdiShare: number;
}

export function useProjection({ months, expenses, cdiShare }: ProjectionParams) {
  const query = new URLSearchParams({ months: String(months), cdiShare: String(cdiShare) });
  if (expenses) query.set("expenses", expenses);
  return useQuery({
    queryKey: ["analytics", "projection", months, expenses, cdiShare],
    queryFn: () => api.get<Projection>(`/api/analytics/projection?${query}`),
    placeholderData: keepPreviousData,
    refetchInterval: summaryRefresh(),
  });
}


export const assistantStatusKey = ["assistant", "status"] as const;

/** Se a assinatura do Claude está conectada. Relida de tempos em tempos, para o anel do menu. */
export function useAssistantStatus() {
  return useQuery({
    queryKey: assistantStatusKey,
    queryFn: () => api.get<AssistantStatus>("/api/assistant/status"),
    refetchInterval: 60_000,
    retry: false,
  });
}

export const conversationKey = (id: string) => ["assistant", "conversation", id] as const;

export function useConversation(id: string | null) {
  return useQuery({
    queryKey: conversationKey(id ?? ""),
    queryFn: () => api.get<Conversation>(`/api/assistant/conversations/${id}`),
    enabled: id !== null,
    retry: false,
  });
}

export interface FlowMonth {
  month: string;
  income: string;
  expenses: string;
}

/** Receitas e gastos dos últimos meses, para o gráfico de barras. */
/** O plano testado no backtest DCA (ADR-037). */
export interface BacktestParams {
  symbol: string;
  amount: string;
  frequency: "monthly" | "weekly";
  day: number;
  /** Quantos anos para trás; null é todo o histórico. */
  years: number | null;
}

export function useBacktest(p: BacktestParams) {
  const query = new URLSearchParams({ symbol: p.symbol, amount: p.amount, frequency: p.frequency, day: String(p.day) });
  if (p.years) query.set("years", String(p.years));
  return useQuery({
    queryKey: ["analytics", "backtest", p],
    queryFn: () => api.get<Backtest>(`/api/analytics/strategy/backtest?${query}`),
    // Arrastar o valor não pisca a tela: o resultado anterior fica até o novo chegar.
    placeholderData: keepPreviousData,
    staleTime: 5 * 60 * 1000,
    refetchInterval: summaryRefresh(),
  });
}

export function useStrategyHistory() {
  return useQuery({
    queryKey: ["analytics", "strategy-history"],
    queryFn: () => api.get<StrategyHistory>("/api/analytics/strategy/history").then((r) => r.assets),
    refetchInterval: summaryRefresh(),
  });
}

export function useDcaPlans() {
  return useQuery({
    queryKey: ["core", "dca-plans"],
    queryFn: () => api.get<{ plans: DcaPlan[] }>("/api/dca-plans").then((r) => r.plans),
    refetchInterval: 30_000,
  });
}

/** As compras dos planos DCA esperando a aprovação da pessoa, lidas do Core (ADR-037). */
export const pendingSignalsKey = ["core", "dca-signals", "pending"] as const;

export function usePendingSignals() {
  return useQuery({
    queryKey: pendingSignalsKey,
    queryFn: () => api.get<{ signals: DcaSignal[] }>("/api/dca-signals?status=pending").then((r) => r.signals),
    refetchInterval: 30_000,
  });
}

export function useStrategySignals() {
  return useQuery({
    queryKey: ["analytics", "strategy-signals"],
    queryFn: () => api.get<StrategySignals>("/api/analytics/strategy/signals?limit=50"),
    refetchInterval: summaryRefresh(30_000),
  });
}

export function useSpendingHistory(months = 6) {
  return useQuery({
    queryKey: ["analytics", "spending-history", months],
    queryFn: () =>
      api.get<{ months: FlowMonth[] }>(`/api/analytics/spending/history?months=${months}`).then((r) => r.months),
    refetchInterval: summaryRefresh(),
  });
}
