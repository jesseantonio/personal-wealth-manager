import { useState } from "react";
import { Link, useNavigate } from "react-router";

import { AskClaude, AskRow } from "@/components/ClaudeDrawer";
import { Donut, type Slice, sliceColors } from "@/components/Donut";
import { FlowChart } from "@/components/FlowChart";
import { Hero, InvestmentsHero } from "@/components/Hero";
import { OrderLabel } from "@/components/OrderLabel";
import { AssetMark, Chevron } from "@/components/icons";
import { LineChart, type Point } from "@/components/LineChart";
import {
  Amount,
  Card,
  Change,
  Chip,
  DualAmount,
  Dropdown,
  Empty,
  ListRow,
  SectionTitle,
  Split,
  SummariesDown,
  Tile,
  Toggle,
} from "@/components/ui";
import type { AccountSummary, Holding } from "@/lib/api";
import {
  byValue,
  date,
  decimal,
  instantDay,
  isNegative,
  isZero,
  money,
  monthName,
  percent,
  periodStart,
  ratio,
  shortDate,
  shortHour,
  subtract,
  sum,
  usd,
} from "@/lib/format";
import { accountTypes, orderStatuses } from "@/lib/labels";
import {
  useAccountSummaries,
  useAssets,
  useHoldings,
  useHoldingsHistory,
  useLoanSummaries,
  useNetWorth,
  useOrders,
  useProjection,
  useRates,
  useSpendingHistory,
} from "@/lib/queries";

const periods = {
  "1M": "1 mês",
  "3M": "3 meses",
  "6M": "6 meses",
  YTD: "No ano",
  "1A": "1 ano",
  TUDO: "Tudo",
} as const;
type Period = keyof typeof periods;
const periodOptions = (Object.keys(periods) as Period[]).map((value) => ({ value, label: periods[value] }));

const views = { patrimonio: "Patrimônio", investimentos: "Investimentos" } as const;
type View = keyof typeof views;

/** A ordem em que os grupos de contas aparecem. */
const groupOrder = ["brokerage", "checking", "savings", "credit_card", "fgts", "pension", "loan"];

/** Um grupo de contas do mesmo tipo, que abre para mostrar cada conta. */
function AccountGroup({ type, accounts, holdings }: { type: string; accounts: AccountSummary[]; holdings: Holding[] }) {
  const [open, setOpen] = useState(false);
  const held = (accountId: string) => holdings.filter((h) => h.accountId === accountId);
  const cryptoValue = sum(holdings.map((h) => h.marketValue));
  const invested = sum(holdings.map((h) => h.invested));
  const value = sum([...accounts.map((a) => a.balance), cryptoValue]);
  const result = holdings.length > 0 ? subtract(cryptoValue, invested) : null;

  return (
    <div className="rounded-2xl bg-surface shadow-[0_1px_2px_rgba(0,0,0,0.04),0_0_0_1px_var(--line)]">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex w-full items-center gap-3 rounded-2xl px-5 py-4 text-left hover:bg-surface-2/50"
      >
        <span className="min-w-0 flex-1">
          <span className="block font-semibold">{accountTypes[type] ?? type}</span>
          <span className="block text-[13px] text-muted">
            {accounts.length} {accounts.length === 1 ? "conta" : "contas"}
          </span>
        </span>
        <span className="flex flex-col items-end gap-0.5">
          <Amount value={value} className={isNegative(value) ? "font-semibold text-bad" : "font-semibold"} />
          {result && <Change amount={result} fraction={ratio(result, invested)} className="text-[12.5px]" />}
        </span>
        <span className="text-muted">
          <Chevron open={open} />
        </span>
      </button>
      {open && (
        <div className="flex flex-col border-t border-line px-5 py-3">
          {accounts.map((account) => {
            const crypto = sum(held(account.accountId).map((h) => h.marketValue));
            return (
              <ListRow
                key={account.accountId}
                title={account.name}
                detail={
                  held(account.accountId).length > 0 ? (
                    <>
                      <Amount value={account.balance} /> em caixa · <Amount value={crypto} /> em cripto
                    </>
                  ) : (
                    account.institution || accountTypes[account.type]
                  )
                }
              >
                <Amount value={sum([account.balance, crypto])} className="font-medium" />
              </ListRow>
            );
          })}
        </div>
      )}
    </div>
  );
}

export function Overview() {
  const navigate = useNavigate();
  const [view, setView] = useState<View>("patrimonio");
  const [period, setPeriod] = useState<Period>("3M");
  const netWorth = useNetWorth(periodStart(period));
  const holdings = useHoldings();
  const summaries = useAccountSummaries();
  const assets = useAssets();
  const orders = useOrders(5);
  const rates = useRates();
  const flow = useSpendingHistory(6);
  const projection = useProjection({ months: 120, expenses: "", cdiShare: 100 });
  const loans = useLoanSummaries();

  const worth = netWorth.data;
  const series = worth?.series ?? [];
  const positions = [...(holdings.data?.holdings ?? [])].sort(byValue((h) => h.marketValue));

  // O patrimônio: quanto mudou desde o primeiro dia do período que tem dado.
  const first = series[0];
  const worthChange = worth && first ? subtract(worth.total, first.total) : null;
  // A carteira: quanto ela vale a mais (ou a menos) do que custou.
  const result = worth ? subtract(worth.marketValue, worth.invested) : null;

  const inDollars = view === "investimentos" && worth?.marketValueUsd != null;
  // Num gráfico em dólar, um dia ainda sem cotação do dólar fica de fora: em
  // reais, ele seria um salto de cinco vezes na mesma linha.
  const invested = (label: string, brl: string, dollars: string | null): Point[] => {
    if (!inDollars) return [{ label, value: Number(brl), text: money(brl) }];
    return dollars ? [{ label, value: Number(dollars), text: usd(dollars) }] : [];
  };
  const daily: Point[] = series.flatMap((point): Point[] => {
    const label = shortDate(point.day);
    if (view === "patrimonio") return [{ label, value: Number(point.total), text: money(point.total) }];
    return invested(label, point.marketValue, point.marketValueUsd);
  });
  // Uma carteira com menos de dois dias ainda é um ponto só no histórico
  // diário: o gráfico de Investimentos usa então a carteira hora a hora (ADR-035).
  const byHour = view === "investimentos" && daily.length < 2;
  const hourly = useHoldingsHistory(byHour);
  const points: Point[] = byHour
    ? (hourly.data?.series ?? []).flatMap((point) =>
        invested(shortHour(point.hour), point.marketValue, point.marketValueUsd),
      )
    : daily;
  const change = view === "patrimonio" ? worthChange : result;
  const rising = !change || !isNegative(change);

  const groups = groupOrder
    .map((type) => ({ type, accounts: summaries.data?.accounts.filter((a) => a.type === type) ?? [] }))
    .filter((group) => group.accounts.length > 0);
  const latest = (index: string) => rates.data?.filter((rate) => rate.index === index).at(-1);
  const indexes = [latest("cdi"), latest("ipca")].filter((rate) => rate !== undefined);

  // Onde está o patrimônio: o saldo positivo de cada tipo de conta, mais a carteira.
  const slices: Slice[] = (() => {
    if (!summaries.data || !holdings.data) return [];
    const rows = groups
      .map((group) => ({
        key: group.type,
        label: accountTypes[group.type] ?? group.type,
        value: sum(group.accounts.map((a) => a.balance).filter((b) => !isNegative(b))),
      }))
      .concat([{ key: "crypto", label: "Cripto", value: holdings.data.marketValue }])
      .filter((row) => !isZero(row.value))
      .sort(byValue((row) => row.value));
    return rows.map((row, i) => ({
      key: row.key,
      label: row.label,
      value: Number(row.value),
      amount: <Amount value={row.value} />,
      color: sliceColors[i % sliceColors.length]!,
    }));
  })();
  const assetsTotal = worth?.assets;

  // Os três números do mês: o que sobrou, o futuro e a próxima conta grande.
  const thisMonth = flow.data?.at(-1);
  const left = thisMonth ? subtract(thisMonth.income, thisMonth.expenses) : null;
  const inTenYears = projection.data?.months.at(-1);
  const nextLoan = loans.data?.loans
    .filter((loan) => loan.next)
    .sort((a, b) => a.next!.due.localeCompare(b.next!.due))[0];

  return (
    <>
      {netWorth.isError && <SummariesDown />}

      <section className="flex flex-col gap-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <Toggle label="O que mostrar" options={views} value={view} onChange={setView} stretch={false} />
          <AskRow>
            <AskClaude prompt="Segue meu holerite deste mês: ">Mandar holerite</AskClaude>
            <AskClaude prompt="Registre um gasto: ">Lançar gasto</AskClaude>
            <AskClaude prompt="Como estão as minhas finanças este mês? O que mudou e onde posso economizar?">
              Como estou este mês?
            </AskClaude>
          </AskRow>
        </div>

        {/* O período do gráfico fica na linha do número grande, à direita, acima do gráfico. */}
        <div className="flex flex-wrap items-end justify-between gap-3">
          {view === "patrimonio" ? (
            <Hero
              label="Patrimônio: o saldo das contas mais a carteira, menos as dívidas"
              value={worth ? <Amount value={worth.total} /> : "—"}
              below={
                worthChange &&
                first && (
                  <>
                    <Change amount={worthChange} fraction={isNegative(first.total) ? null : ratio(worthChange, first.total)} />
                    <span className="text-muted">desde {shortDate(first.day)}</span>
                  </>
                )
              }
            />
          ) : (
            worth && (
              <InvestmentsHero
                marketValue={worth.marketValue}
                marketValueUsd={worth.marketValueUsd}
                invested={worth.invested}
              />
            )
          )}
          <Dropdown
            label="Período do gráfico"
            options={periodOptions}
            value={period}
            onChange={setPeriod}
            align="end"
            className="ml-auto"
          />
        </div>

        {points.length >= 2 ? (
          <LineChart
            label={`${views[view]} de ${points[0]!.label} a ${points.at(-1)!.label}`}
            points={points}
            tone={rising ? "up" : "down"}
          />
        ) : (
          <div className="grid h-[180px] place-items-center rounded-2xl border border-dashed border-line px-4 text-center text-[13.5px] text-muted">
            {view === "patrimonio"
              ? "O gráfico aparece a partir do segundo dia com movimento no período."
              : "O gráfico aparece a partir da segunda hora com carteira."}
          </div>
        )}
      </section>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <Link to="/gastos" className="rounded-2xl transition-transform hover:-translate-y-0.5">
          <Tile
            label={thisMonth ? `Sobra de ${monthName(thisMonth.month).split(" ")[0]}` : "Sobra do mês"}
            value={
              left ? <Amount value={left} className={isNegative(left) ? "text-bad" : "text-accent"} /> : "—"
            }
            detail={
              thisMonth && (
                <>
                  entrou <Amount value={thisMonth.income} /> · saiu <Amount value={thisMonth.expenses} />
                </>
              )
            }
          />
        </Link>
        <Link to="/planejamento" className="rounded-2xl transition-transform hover:-translate-y-0.5">
          <Tile
            label="Patrimônio em 10 anos"
            value={inTenYears ? <Amount value={inTenYears.netWorth} /> : "—"}
            detail={
              projection.data?.assumptions.expensesSource === "none"
                ? "ainda sem gastos lançados: estimativa otimista"
                : "se tudo continuar como está"
            }
          />
        </Link>
        <Link to="/planejamento" className="rounded-2xl transition-transform hover:-translate-y-0.5">
          <Tile
            label="Próxima parcela"
            value={nextLoan?.next ? <Amount value={nextLoan.next.payment} /> : "—"}
            detail={nextLoan?.next ? `${nextLoan.name} · ${date(nextLoan.next.due)}` : "nenhum financiamento"}
          />
        </Link>
      </div>

      <Split>
        <Card title="Onde está o patrimônio" hint="clique para ver na Carteira">
          {slices.length === 0 ? (
            <Empty>Nada ainda. Peça ao Claude para criar as suas contas.</Empty>
          ) : (
            <Donut
              label="Onde está o patrimônio"
              slices={slices}
              center={{ title: "ativos", value: assetsTotal ? <Amount value={assetsTotal} /> : "—" }}
              onSelect={() => navigate("/carteira")}
            />
          )}
        </Card>
        <Card title="Receitas e gastos" hint="clique num mês para ver os gastos">
          {flow.isError && <SummariesDown />}
          {flow.data && (
            <FlowChart months={flow.data} onSelect={(month) => navigate(`/gastos?mes=${month}`)} />
          )}
        </Card>
      </Split>

      <Split>
        <section className="flex flex-col gap-3">
          <SectionTitle action={<Link to="/carteira" className="text-[13px] text-muted hover:text-ink">ver tudo</Link>}>
            Contas
          </SectionTitle>
          {summaries.data && groups.length === 0 && (
            <Card>
              <Empty>Nenhuma conta ainda.</Empty>
              <AskRow>
                <AskClaude prompt="Crie a minha conta corrente: ">Criar conta</AskClaude>
              </AskRow>
            </Card>
          )}
          {groups.map((group) => (
            <AccountGroup
              key={group.type}
              type={group.type}
              accounts={group.accounts}
              holdings={positions.filter((h) => group.accounts.some((a) => a.accountId === h.accountId))}
            />
          ))}
        </section>

        <section className="flex flex-col gap-3">
          <SectionTitle action={<Link to="/ordens" className="text-[13px] text-muted hover:text-ink">ordens</Link>}>
            Ativos
          </SectionTitle>
          <Card>
            {holdings.data && positions.length === 0 && (
              <>
                <Empty>Nenhum ativo ainda.</Empty>
                <AskRow>
                  <AskClaude prompt="Compre R$ 100 de BTC na minha corretora.">Comprar BTC</AskClaude>
                </AskRow>
              </>
            )}
            <div className="flex flex-col">
              {positions.map((h) => (
                <ListRow
                  key={h.accountId + h.symbol}
                  leading={<AssetMark symbol={h.symbol} />}
                  title={h.symbol}
                  detail={`${decimal(h.quantity)} · ${assets.data?.find((a) => a.symbol === h.symbol)?.name ?? ""}`}
                >
                  <span className="flex items-center gap-3">
                    <DualAmount usd={h.marketValueUsd} brl={h.marketValue} />
                    {h.result && (
                      <Chip tone={isNegative(h.result) ? "bad" : "good"}>{percent(ratio(h.result, h.invested))}</Chip>
                    )}
                  </span>
                </ListRow>
              ))}
            </div>
          </Card>

          <Card title="Últimas ordens">
            {orders.data?.length === 0 && <Empty>Nenhuma ordem ainda.</Empty>}
            <div className="flex flex-col">
              {orders.data?.map((order) => (
                <ListRow key={order.orderId} title={<OrderLabel order={order} />} detail={instantDay(order.createdAt)}>
                  <Chip tone={orderStatuses[order.status].tone}>{orderStatuses[order.status].label}</Chip>
                </ListRow>
              ))}
            </div>
          </Card>

          {indexes.length > 0 && (
            <div className="flex flex-wrap gap-2 text-[13px] text-muted">
              {indexes.map((rate) => (
                <span key={rate.index} className="rounded-full bg-surface px-3 py-1.5 shadow-[0_0_0_1px_var(--line)]">
                  {rate.index.toUpperCase()} de {monthName(rate.month)}:{" "}
                  <b className="text-ink tabular-nums">{decimal(rate.rate)}%</b>
                </span>
              ))}
            </div>
          )}
        </section>
      </Split>
    </>
  );
}
