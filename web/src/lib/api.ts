// Cliente da API. Os tipos vêm do OpenAPI de contracts/http (npm run gen:api):
// um campo que muda no contrato quebra a compilação aqui, e não a tela.
import type { components as Analytics, paths as AnalyticsPaths } from "@/api/analytics";
import type { components as Assistant } from "@/api/assistant";
import type { components as Core, paths as CorePaths } from "@/api/core";
import { currentProfile } from "@/lib/profile";

export type Account = Core["schemas"]["Account"];
export type AccountType = Core["schemas"]["AccountType"];
export type Asset = Core["schemas"]["Asset"];
export type Order = Core["schemas"]["Order"];
export type OrderStatus = Core["schemas"]["OrderStatus"];
export type FailureReason = NonNullable<Order["failureReason"]>;
export type Transaction = Core["schemas"]["Transaction"];
export type Subscription = Core["schemas"]["Subscription"];
export type SalaryList = Core["schemas"]["SalaryList"];
export type Loan = Core["schemas"]["Loan"];
export type Profile = Core["schemas"]["Profile"];
export type DcaPlan = Core["schemas"]["DcaPlan"];
export type DcaSignal = Core["schemas"]["DcaSignal"];
export type ProfileList =
  CorePaths["/api/profiles"]["get"]["responses"]["200"]["content"]["application/json"];

export type AccountSummary = Analytics["schemas"]["AccountSummary"];
export type Holding = Analytics["schemas"]["Holding"];
export type NetWorth = Analytics["schemas"]["NetWorth"];
export type HoldingsHistory = Analytics["schemas"]["HoldingsHistory"];
export type MonthlySpending = Analytics["schemas"]["MonthlySpending"];
export type Price = Analytics["schemas"]["Price"];
export type Rate = Analytics["schemas"]["Rate"];
export type UsdRate = Analytics["schemas"]["UsdRate"];
export type LoanSummary = Analytics["schemas"]["LoanSummary"];
export type PrepaymentSimulation = Analytics["schemas"]["PrepaymentSimulation"];
export type Projection = Analytics["schemas"]["Projection"];
export type Backtest = Analytics["schemas"]["Backtest"];
export type StrategySignals = Analytics["schemas"]["StrategySignals"];
export type StrategySignal = Analytics["schemas"]["StrategySignal"];
export type StrategyHistory =
  AnalyticsPaths["/api/analytics/strategy/history"]["get"]["responses"]["200"]["content"]["application/json"];
export type ProjectionMonth = Analytics["schemas"]["ProjectionMonth"];
export type AssistantStatus = Assistant["schemas"]["Status"];
export type Conversation = Assistant["schemas"]["Conversation"];
export type ChatMessage = Assistant["schemas"]["Message"];
export type Proposal = Assistant["schemas"]["Proposal"];
export type MessageRequest = Assistant["schemas"]["MessageRequest"];
export type Holdings =
  AnalyticsPaths["/api/analytics/holdings"]["get"]["responses"]["200"]["content"]["application/json"];

/** Uma resposta de erro da API: o status e a mensagem de {"error": "..."}. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    /** O corpo inteiro: a ordem recusada (409) traz também o orderId. */
    readonly body: Record<string, unknown> = {},
  ) {
    super(message);
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  // As listas, os cadastros e os resumos são do perfil escolhido (ADR-036).
  const profile = currentProfile();
  if (profile) headers["X-Profile-Id"] = profile;
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, "Não foi possível falar com o Core. O sistema está no ar?");
  }
  if (response.status === 204) return undefined as T;

  const data = (await response.json().catch(() => ({}))) as Record<string, unknown>;
  if (!response.ok) {
    const message = typeof data.error === "string" ? data.error : `erro ${response.status}`;
    throw new ApiError(response.status, message, data);
  }
  return data as T;
}

export const api = {
  get: <T>(path: string) => request<T>("GET", path),
  post: <T>(path: string, body: unknown) => request<T>("POST", path, body),
  put: <T>(path: string, body: unknown) => request<T>("PUT", path, body),
  delete: (path: string) => request<void>("DELETE", path),
};

/** Os estados em que a ordem ainda está andando: a tela a relê bem depressa. */
export const activeStatuses: ReadonlySet<OrderStatus> = new Set(["reserved", "reversal_requested"]);

/** Por quanto tempo uma ordem compensada ainda é relida, devagar. */
const lateExecutionWindow = 3 * 60_000;

/**
 * De quanto em quanto tempo reler uma ordem, em milissegundos, ou false se
 * ela não muda mais.
 *
 * Uma ordem compensada ainda pode mudar: se a corretora executar depois do
 * prazo, ela passa a "desfazendo" e depois a "desfeita" (cenário F7). Por isso
 * continua sendo relida, devagar, por alguns minutos.
 */
export function orderPoll(order: Pick<Order, "status" | "updatedAt">, whenActive: number): number | false {
  if (activeStatuses.has(order.status)) return whenActive;
  if (order.status === "compensated" && Date.now() - Date.parse(order.updatedAt) < lateExecutionWindow) {
    return 5_000;
  }
  return false;
}
