// Estratégia (ADR-037): o backtest do DCA nos últimos anos, por ativo, e os
// planos DCA com os alertas e as ordens que eles geraram, com o acerto de
// cada um. Como toda tela, sem formulários: o plano é pedido ao Claude.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import { AskClaude, AskRow } from "@/components/ClaudeDrawer";
import { LineChart, type Point } from "@/components/LineChart";
import {
  Amount,
  Button,
  Card,
  Change,
  Chip,
  Empty,
  numeric,
  Notice,
  SectionTitle,
  Slider,
  SummariesDown,
  Table,
  Tile,
  Toggle,
} from "@/components/ui";
import { api, ApiError, type Backtest, type DcaPlan, type DcaSignal, type StrategySignal } from "@/lib/api";
import { useFreshness } from "@/lib/freshness";
import { date, decimal, instant, isNegative, money } from "@/lib/format";
import {
  type BacktestParams,
  useAccounts,
  useBacktest,
  useDcaPlans,
  usePendingSignals,
  useStrategyHistory,
  useStrategySignals,
} from "@/lib/queries";

const symbols = { BTC: "Bitcoin", ETH: "Ethereum" } as const;
type Symbol = keyof typeof symbols;

const periods = { "1": "1 ano", "3": "3 anos", "5": "5 anos", all: "Tudo" } as const;
type Period = keyof typeof periods;

const frequencies = { monthly: "Todo mês", weekly: "Toda semana" } as const;

/** Um percentual da API ("33.20") como a tela mostra: "+33,20%". */
function pct(value: string | null | undefined): string {
  if (value == null) return "—";
  return `${isNegative(value) || /^0(\.0+)?$/.test(value) ? "" : "+"}${decimal(value)}%`;
}

function Pct({ value }: { value: string | null | undefined }) {
  const down = value != null && isNegative(value);
  return (
    <span className={value == null ? "text-muted" : down ? "text-bad tabular-nums" : "text-accent tabular-nums"}>
      {pct(value)}
    </span>
  );
}

/** Quando a compra acontece, em palavras. */
function when(frequency: "monthly" | "weekly", day: number): string {
  if (frequency === "weekly") {
    return `toda ${["segunda", "terça", "quarta", "quinta", "sexta", "sábado", "domingo"][day - 1]}`;
  }
  return `todo dia ${day}`;
}

// ---------- Backtest ----------

function Result({ result, other }: { result: Backtest; other: Backtest | undefined }) {
  const points: Point[] = result.series.map((p) => ({
    label: date(p.day),
    value: Number(p.value),
    text: `${money(p.value)} · investido ${money(p.invested)}`,
  }));
  const rising = !isNegative(result.profit);
  const otherSymbol = result.symbol === "BTC" ? "ETH" : "BTC";
  return (
    <>
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Tile
          label="Investido"
          value={<Amount value={result.invested} />}
          detail={`${result.purchases} compras de ${money(result.plan.amount)}`}
        />
        <Tile
          label="Valeria hoje"
          value={<Amount value={result.value} />}
          detail={<Change amount={result.profit} />}
        />
        <Tile
          label="Rentabilidade"
          value={<Pct value={result.returnPercent} />}
          detail={result.annualizedPercent ? `${pct(result.annualizedPercent)} ao ano` : "menos de um ano: sem taxa anual"}
        />
        <Tile
          label="Tudo de uma vez, no começo"
          value={<Pct value={result.lumpSum.returnPercent} />}
          detail={<span className="sensitive">{money(result.lumpSum.value)}</span>}
        />
      </div>
      {points.length > 1 && (
        <div className="flex flex-col gap-2">
          <LineChart
            label={`Valor do plano DCA de ${result.symbol} contra o investido`}
            points={points}
            baseline={result.series.map((p) => Number(p.invested))}
            tone={rising ? "up" : "down"}
          />
          <p className="flex flex-wrap gap-x-4 text-[12.5px] text-muted">
            <span>
              <span className={rising ? "text-accent" : "text-bad"}>━</span> valor do plano
            </span>
            <span>┅ total investido</span>
            {result.worst && (
              <span>
                pior momento: {date(result.worst.day)}, <Pct value={result.worst.returnPercent} />
              </span>
            )}
          </p>
        </div>
      )}
      <p className="text-[13px] text-muted">
        Preço médio <span className="sensitive">{money(result.averagePrice)}</span>, contra{" "}
        <span className="sensitive">{money(result.lastPrice)}</span> no último fechamento ({date(result.end)}).
        Taxa da corretora de 0,1% em cada compra (<span className="sensitive">{money(result.fees)}</span> no total).
        {other && (
          <>
            {" "}
            O mesmo plano em {otherSymbol}: <Pct value={other.returnPercent} />.
          </>
        )}
      </p>
    </>
  );
}

function Years({ result }: { result: Backtest }) {
  return (
    <Table
      head={
        <tr>
          <th>Ano</th>
          <th className={numeric}>Aportado no ano</th>
          <th className={numeric}>Valor no fim do ano</th>
          <th className={numeric}>DCA no ano</th>
          <th className={numeric}>{result.symbol} no ano</th>
        </tr>
      }
    >
      {[...result.years].reverse().map((y) => (
        <tr key={y.year}>
          <td>
            {y.year} {y.partial && <span className="text-[12px] text-muted">(parcial)</span>}
          </td>
          <td className={numeric}>
            <Amount value={y.invested} />
          </td>
          <td className={numeric}>
            <Amount value={y.value} />
          </td>
          <td className={numeric}>
            <Pct value={y.dcaReturnPercent} />
          </td>
          <td className={numeric}>
            <Pct value={y.assetChangePercent} />
          </td>
        </tr>
      ))}
    </Table>
  );
}

function BacktestSection() {
  const [symbol, setSymbol] = useState<Symbol>("BTC");
  const [frequency, setFrequency] = useState<"monthly" | "weekly">("monthly");
  const [amount, setAmount] = useState(500);
  const [period, setPeriod] = useState<Period>("3");
  const history = useStrategyHistory();

  const params: BacktestParams = {
    symbol,
    amount: `${amount}.00`,
    frequency,
    // O dia 5 (logo depois do salário) ou a segunda-feira.
    day: frequency === "monthly" ? 5 : 1,
    years: period === "all" ? null : Number(period),
  };
  const result = useBacktest(params);
  const other = useBacktest({ ...params, symbol: symbol === "BTC" ? "ETH" : "BTC" });
  const source = history.data?.find((a) => a.symbol === symbol);

  const prompt =
    `Crie um plano DCA de ${money(params.amount)} em ${symbol}, ${when(frequency, params.day)}, ` +
    "no modo alerta, na minha conta de corretora.";

  return (
    <Card
      title="Backtest do DCA"
      hint="comprar o mesmo valor em datas fixas, sem olhar o preço: o que teria acontecido"
    >
      <div className="grid gap-4 md:grid-cols-2">
        <div className="flex flex-col gap-3">
          <Toggle label="Ativo" options={symbols} value={symbol} onChange={setSymbol} />
          <Toggle label="Frequência" options={frequencies} value={frequency} onChange={setFrequency} />
          <Toggle label="Período" options={periods} value={period} onChange={setPeriod} />
        </div>
        <div className="flex flex-col justify-center gap-2">
          <Slider
            label={`Cada compra (${when(frequency, params.day)})`}
            value={amount}
            min={50}
            max={5000}
            step={50}
            onChange={setAmount}
            display={money(params.amount)}
          />
          <p className="text-[12.5px] text-muted">
            {source
              ? `Fechamentos diários ${source.source === "binance" ? "reais da Binance" : "simulados"} de ${date(source.firstDay)} a ${date(source.through)} (${source.days} dias).`
              : "O histórico de preços chega pelo Collector, uma vez por hora."}{" "}
            É um teste com o passado, não uma recomendação.
          </p>
        </div>
      </div>

      {result.isError && !result.data ? (
        result.error instanceof ApiError && result.error.status === 422 ? (
          <Notice tone="warn">{result.error.message}</Notice>
        ) : (
          <SummariesDown />
        )
      ) : result.data ? (
        <div className={result.isPlaceholderData ? "opacity-60 transition-opacity" : "transition-opacity"}>
          <div className="flex flex-col gap-4">
            <Result result={result.data} other={other.data} />
          </div>
        </div>
      ) : (
        <Empty>Calculando…</Empty>
      )}

      <AskRow>
        <AskClaude prompt={prompt}>Criar um plano com estes valores</AskClaude>
        <AskClaude prompt={`Explique o backtest do DCA de ${money(params.amount)} em ${symbol} ${when(frequency, params.day)} nos últimos ${periods[period]}, ano a ano.`}>
          Explicar este resultado
        </AskClaude>
      </AskRow>

      {result.data && result.data.years.length > 0 && (
        <div className="flex flex-col gap-2 pt-2">
          <SectionTitle>Rentabilidade por ano</SectionTitle>
          <Years result={result.data} />
        </div>
      )}
    </Card>
  );
}

// ---------- Planos, alertas e ordens ----------

function PlanRow({ plan, account }: { plan: DcaPlan; account: string }) {
  return (
    <li className="flex flex-wrap items-center justify-between gap-3 border-t border-line py-3 first:border-t-0">
      <div className="flex min-w-0 flex-col gap-0.5">
        <span className="font-medium">
          <span className="sensitive">{money(plan.amount)}</span> de {plan.symbol}, {when(plan.frequency, plan.day)}
        </span>
        <span className="text-[13px] text-muted">
          {account} · {plan.signals} {plan.signals === 1 ? "sinal" : "sinais"}
          {plan.nextDueOn ? ` · próxima data ${date(plan.nextDueOn)}` : ""}
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Chip tone={plan.mode === "order" ? "warn" : "wait"}>
          {plan.mode === "order" ? "compra com aprovação" : "só alerta"}
        </Chip>
        {plan.active ? (
          <>
            <AskClaude prompt={`Rode agora o plano DCA ${plan.planId} (${money(plan.amount)} de ${plan.symbol}).`}>
              Rodar agora
            </AskClaude>
            <AskClaude prompt={`Encerre o plano DCA ${plan.planId} (${money(plan.amount)} de ${plan.symbol}).`}>
              Encerrar
            </AskClaude>
          </>
        ) : (
          <Chip tone="wait">encerrado</Chip>
        )}
      </div>
    </li>
  );
}

const statusChip: Record<StrategySignal["status"], [string, "good" | "warn" | "bad" | "wait"]> = {
  alerted: ["alerta", "wait"],
  pending: ["esperando você", "warn"],
  ordered: ["aprovada: ordem enviada", "good"],
  rejected: ["aprovada, sem saldo", "bad"],
  dismissed: ["dispensada", "wait"],
};

// ---------- Aprovação ----------

/** Uma compra proposta por um plano, com os botões de aprovar e dispensar. */
function PendingCard({ signal }: { signal: DcaSignal }) {
  const client = useQueryClient();
  const { expectAccount } = useFreshness();
  const decide = useMutation({
    mutationFn: (decision: "approve" | "dismiss") =>
      api.post<DcaSignal>(`/api/dca-signals/${signal.signalId}/${decision}`, {}),
    onSettled: (decided) => {
      // Aprovada, a ordem reservou o saldo: os resumos mostram "atualizando" até alcançarem.
      if (decided?.orderId) void expectAccount(decided.accountId);
      void client.invalidateQueries({ queryKey: ["core"] });
      for (const delay of [600, 2_000, 5_000]) {
        setTimeout(() => void client.invalidateQueries({ queryKey: ["analytics", "strategy-signals"] }), delay);
      }
    },
  });
  const error = decide.error instanceof ApiError ? decide.error.message : null;
  return (
    <li className="flex flex-col gap-3 rounded-2xl border border-warn bg-warn-soft/40 p-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <span className="font-medium">
          Comprar <span className="sensitive">{money(signal.amount)}</span> de {signal.symbol}
        </span>
        <span className="text-[13px] text-muted">plano DCA · data {date(signal.dueOn)}</span>
      </div>
      <p className="text-[13px] text-muted">
        A ordem só sai quando você aprova: ela é executada na corretora simulada, ao preço do momento, e reserva o
        saldo da corretora.
      </p>
      {error && <Notice>{error}</Notice>}
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" disabled={decide.isPending} onClick={() => decide.mutate("approve")}>
          Aprovar compra
        </Button>
        <Button variant="ghost" disabled={decide.isPending} onClick={() => decide.mutate("dismiss")}>
          Dispensar
        </Button>
      </div>
    </li>
  );
}

function Approvals() {
  const pending = usePendingSignals();
  if (!pending.data || pending.data.length === 0) return null;
  return (
    <Card title="Esperando sua aprovação" hint="compras propostas pelos planos DCA: nada é comprado sem você">
      <ul className="flex flex-col gap-3">
        {pending.data.map((signal) => (
          <PendingCard key={signal.signalId} signal={signal} />
        ))}
      </ul>
    </Card>
  );
}

function Signals() {
  const signals = useStrategySignals();
  if (signals.isError && !signals.data) return <SummariesDown />;
  const data = signals.data;
  if (!data) return <Empty>Carregando…</Empty>;
  if (data.signals.length === 0) {
    return <Empty>Nenhum alerta ainda: cada plano gera um na data dele, ou quando você pede para rodar agora.</Empty>;
  }
  const s = data.summary;
  return (
    <div className="flex flex-col gap-4">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-3">
        <Tile
          label="Acerto"
          value={s.hitRatePercent ? `${decimal(s.hitRatePercent)}%` : "—"}
          detail={`${s.hits} de ${s.measured} alertas no lucro agora`}
        />
        <Tile label="Retorno médio desde o alerta" value={<Pct value={s.averageReturnPercent} />} />
        <Tile label="Alertas" value={s.signals} detail="dos planos deste perfil" />
      </div>
      <Table
        head={
          <tr>
            <th>Quando</th>
            <th>Compra</th>
            <th>Estado</th>
            <th className={numeric}>Preço no alerta</th>
            <th className={numeric}>Agora</th>
            <th className={numeric}>Desde então</th>
          </tr>
        }
      >
        {data.signals.map((signal) => {
          const [label, tone] = statusChip[signal.status];
          return (
            <tr key={signal.signalId}>
              <td className="whitespace-nowrap">{instant(signal.raisedAt)}</td>
              <td className="whitespace-nowrap">
                <span className="sensitive">{money(signal.amount)}</span> de {signal.symbol}
              </td>
              <td>
                <Chip tone={tone}>{label}</Chip>
              </td>
              <td className={numeric}>{signal.signalPrice ? <Amount value={signal.signalPrice} /> : "—"}</td>
              <td className={numeric}>{signal.currentPrice ? <Amount value={signal.currentPrice} /> : "—"}</td>
              <td className={numeric}>
                <Pct value={signal.returnPercent} />
              </td>
            </tr>
          );
        })}
      </Table>
    </div>
  );
}

function PlansSection() {
  const plans = useDcaPlans();
  const accounts = useAccounts();
  const name = (id: string) => accounts.data?.find((a) => a.accountId === id)?.name ?? "conta";
  return (
    <Card title="Planos DCA" hint="em cada data, um alerta; no modo compra, uma compra que você aprova">
      {plans.data && plans.data.length > 0 ? (
        <ul className="flex flex-col">
          {plans.data.map((plan) => (
            <PlanRow key={plan.planId} plan={plan} account={name(plan.accountId)} />
          ))}
        </ul>
      ) : (
        <Empty>
          Nenhum plano ainda. Teste no backtest acima e peça ao Claude para criar um: só com alertas, ou propondo a
          compra em cada data, para você aprovar.
        </Empty>
      )}
      <AskRow>
        <AskClaude prompt="Crie um plano DCA de R$ 200,00 em BTC, todo dia 5, no modo compra, na minha conta de corretora.">
          Novo plano que compra
        </AskClaude>
        <AskClaude prompt="Como estão os alertas dos meus planos DCA? Quantos acertaram?">Como estão os alertas?</AskClaude>
      </AskRow>
      <div className="flex flex-col gap-2 pt-2">
        <SectionTitle>Alertas e ordens</SectionTitle>
        <Signals />
      </div>
    </Card>
  );
}

export function Strategy() {
  return (
    <div className="flex flex-col gap-6">
      <Approvals />
      <BacktestSection />
      <PlansSection />
    </div>
  );
}
