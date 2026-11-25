// Planejamento (ADR-029 e ADR-033): a projeção do patrimônio, os salários, o
// FGTS e os financiamentos, com controles deslizantes para testar hipóteses e
// simular uma amortização extra. Cadastrar e atualizar é com o Claude.
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { AskClaude, AskRow } from "@/components/ClaudeDrawer";
import { Hero } from "@/components/Hero";
import { LineChart, type Point } from "@/components/LineChart";
import {
  Amount,
  Bar,
  Card,
  Chip,
  Dropdown,
  Empty,
  ListRow,
  Notice,
  Slider,
  Split,
  SummariesDown,
  Tile,
  Toggle,
} from "@/components/ui";
import { api, type Loan, type LoanSummary, type PrepaymentSimulation } from "@/lib/api";
import { capitalized, date, decimal, isNegative, money, monthName, ratio, subtract, sum, toCents } from "@/lib/format";
import { loanSystems } from "@/lib/labels";
import { useAccountSummaries, useLoans, useLoanSummaries, useProjection, useSalaries } from "@/lib/queries";

const horizons = { "1": "1 ano", "5": "5 anos", "10": "10 anos", "20": "20 anos", "30": "30 anos" } as const;
type Horizon = keyof typeof horizons;
const horizonOptions = (Object.keys(horizons) as Horizon[]).map((value) => ({ value, label: horizons[value] }));

const monthNames = [
  "janeiro", "fevereiro", "março", "abril", "maio", "junho",
  "julho", "agosto", "setembro", "outubro", "novembro", "dezembro",
];

/** O mês daqui a n meses, como "2027-06". */
function monthAhead(n: number): string {
  const now = new Date();
  const d = new Date(now.getFullYear(), now.getMonth() + n, 1);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
}

/** Arredonda um valor de controle para reais inteiros, no formato da API. */
const reais = (n: number) => `${Math.round(n)}.00`;

// ---------- Projeção ----------

const sources = {
  informed: "o valor escolhido no controle",
  average: "a média dos gastos lançados nos últimos meses, fora as parcelas de financiamento",
  none: "nenhum gasto lançado ainda: escolha no controle quanto você gasta",
} as const;

function ProjectionSection() {
  const [years, setYears] = useState<Horizon>("10");
  // null usa a média dos gastos lançados; um número é a hipótese da pessoa.
  const [expenses, setExpenses] = useState<number | null>(null);
  const [cdiShare, setCdiShare] = useState(100);
  const projection = useProjection({
    months: Number(years) * 12,
    expenses: expenses === null ? "" : reais(expenses),
    cdiShare,
  });
  const data = projection.data;
  const end = data?.months.at(-1);
  const a = data?.assumptions;

  const points: Point[] = (data?.months ?? []).map((m) => ({
    label: monthName(m.month),
    value: Number(m.netWorth),
    text: money(m.netWorth),
  }));
  const rising = data && end ? toCents(end.netWorth) >= toCents(data.now.netWorth) : true;
  const income = a ? Number(a.monthlyIncome) : 0;
  const expensesMax = Math.max(10_000, Math.ceil((income * 1.5) / 1_000) * 1_000);

  return (
    <>
      {projection.isError && <SummariesDown />}
      {a?.expensesSource === "none" && (
        <Notice tone="warn">
          A projeção ainda não desconta gastos: não há mês fechado com gastos lançados. Escolha quanto você gasta por mês
          no controle "Gastos por mês", logo abaixo.
        </Notice>
      )}
      <section className="flex flex-col gap-5">
        {/* O horizonte fica na linha do número grande, à direita, acima do gráfico, como na Visão geral. */}
        <div className="flex flex-wrap items-end justify-between gap-3">
          <Hero
            label={`Patrimônio projetado em ${horizons[years]}, se tudo continuar como está`}
            value={end ? <Amount value={end.netWorth} className={isNegative(end.netWorth) ? "text-bad" : ""} /> : "—"}
            below={
              data && (
                <span className="text-muted">
                  hoje: <Amount value={data.now.netWorth} /> · uma estimativa, não uma recomendação
                </span>
              )
            }
          />
          <Dropdown
            label="Horizonte da projeção"
            options={horizonOptions}
            value={years}
            onChange={setYears}
            align="end"
            className="ml-auto"
          />
        </div>
        {points.length >= 2 && (
          <LineChart label={`Patrimônio projetado até ${points.at(-1)!.label}`} points={points} tone={rising ? "up" : "down"} />
        )}
        {end && (
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <Tile label="Dinheiro em conta" value={<Amount value={end.liquid} />} detail={`em ${monthName(end.month)}`} />
            <Tile label="FGTS" value={<Amount value={end.fgts} />} detail="8% do bruto por mês, 3% ao ano" />
            <Tile label="Dívida dos financiamentos" value={<Amount value={end.debt} />} detail="pela tabela" />
            <Tile label="Investimentos" value={<Amount value={end.investments} />} detail="ficam com o valor de hoje" />
          </div>
        )}
      </section>

      <Card title="E se…?" hint="arraste e veja a projeção mudar">
        {a && (
          <div className="grid grid-cols-1 gap-5 md:grid-cols-2">
            <Slider
              label="Gastos por mês"
              min={0}
              max={expensesMax}
              step={100}
              value={expenses ?? Math.round(Number(a.expenses))}
              onChange={setExpenses}
              display={<Amount value={expenses === null ? a.expenses : reais(expenses)} />}
              hint={
                <>
                  {sources[expenses === null ? a.expensesSource : "informed"]}
                  {expenses !== null && (
                    <>
                      {" · "}
                      <button type="button" className="underline hover:text-ink" onClick={() => setExpenses(null)}>
                        voltar à média
                      </button>
                    </>
                  )}
                </>
              }
            />
            <Slider
              label="Rendimento do dinheiro em conta"
              min={0}
              max={150}
              step={5}
              value={cdiShare}
              onChange={setCdiShare}
              display={`${cdiShare}% do CDI`}
              hint={
                a.cdiMonthly
                  ? `CDI de ${a.cdiMonth ? monthName(a.cdiMonth) : "—"}: ${decimal(a.cdiMonthly)}% ao mês, só sobre saldo positivo`
                  : "sem CDI coletado ainda"
              }
            />
          </div>
        )}
        {a && (
          <div className="grid grid-cols-1 gap-3 text-[13px] sm:grid-cols-2">
            <span className="text-muted">
              Renda líquida: <Amount value={a.monthlyIncome} className="text-ink" /> por mês ({a.salaries} salário(s), com 13º
              e férias na carteira assinada)
            </span>
            <span className="text-muted">
              FGTS: <Amount value={a.monthlyFgtsDeposit} className="text-ink" /> por mês, rendendo 3% ao ano (TR em zero)
            </span>
          </div>
        )}
      </Card>
    </>
  );
}

// ---------- Salários ----------

function SalariesCard() {
  const salaries = useSalaries();
  const accounts = useAccountSummaries();
  const data = salaries.data;
  const fgts = sum(accounts.data?.accounts.filter((a) => a.type === "fgts").map((a) => a.balance) ?? []);

  return (
    <Card title="Salários e FGTS" hint={data && data.salaries.length > 0 ? <>líquido: <Amount value={data.monthlyNet} /> por mês</> : undefined}>
      {data && data.salaries.length === 0 && <Empty>Nenhum salário. Mande o holerite ao Claude para cadastrar.</Empty>}
      <div className="flex flex-col">
        {data?.salaries.map((s) => (
          <ListRow
            key={s.salaryId}
            title={s.name}
            detail={
              <>
                bruto <Amount value={s.gross} /> · dia {s.payDay}
                {s.vacationMonth ? ` · férias em ${monthNames[s.vacationMonth - 1]}` : ""}
              </>
            }
          >
            {s.fgts && <Chip tone="good">FGTS</Chip>}
            <Amount value={s.net} className="font-medium" />
          </ListRow>
        ))}
      </div>
      <div className="grid grid-cols-2 gap-3">
        <Tile label="Saldo do FGTS" value={<Amount value={fgts} />} detail="o último informado" />
        <Tile label="Depósito por mês" value={data ? <Amount value={data.monthlyFgts} /> : "—"} detail="8% do bruto" />
      </div>
      <AskRow>
        <AskClaude prompt="Segue meu holerite: ">Mandar holerite</AskClaude>
        <AskClaude prompt="Segue o extrato do meu FGTS; atualize o saldo: ">Atualizar FGTS</AskClaude>
        <AskClaude prompt="Saí do emprego; encerre o salário: ">Encerrar salário</AskClaude>
      </AskRow>
    </Card>
  );
}

// ---------- Financiamentos ----------

function LoanCard({ loan, summary }: { loan: Loan; summary?: LoanSummary }) {
  const next = summary?.next;
  // Quanto já foi pago do valor financiado, quando o contrato informa o valor.
  const paid = loan.originalAmount ? Math.min(1, Math.max(0, 1 - ratio(loan.outstanding, loan.originalAmount))) : null;
  return (
    <div className="flex flex-col gap-3 rounded-2xl bg-surface-2/50 p-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="truncate font-semibold">{loan.name}</div>
          <div className="truncate text-[13px] text-muted">
            {[loan.lender, loanSystems[loan.system], `${decimal(loan.annualRate)}% ao ano`].filter(Boolean).join(" · ")}
          </div>
        </div>
        <div className="flex flex-col items-end">
          <Amount value={loan.outstanding} className="font-display text-[20px] font-semibold text-bad" />
          <span className="text-[12px] text-muted">saldo devedor em {date(loan.asOf)}</span>
        </div>
      </div>
      {paid !== null && (
        <div className="flex flex-col gap-1">
          <Bar fraction={paid} />
          <span className="text-[12px] text-muted">
            {Math.round(paid * 100)}% pago de <Amount value={loan.originalAmount!} />
          </span>
        </div>
      )}
      {summary?.error && <Notice tone="warn">A tabela não fecha: {summary.error}</Notice>}
      {summary?.summary && (
        <div className="grid grid-cols-3 gap-2 text-[13px]">
          <span>
            <span className="block text-muted">próxima parcela</span>
            {next ? <Amount value={next.payment} className="font-medium" /> : "—"}
            {next && <span className="block text-[12px] text-muted">{date(next.due)}</span>}
          </span>
          <span>
            <span className="block text-muted">quitação</span>
            <span className="font-medium">{summary.summary.payoff ? monthName(summary.summary.payoff) : "—"}</span>
            <span className="block text-[12px] text-muted">{summary.summary.installments} parcelas</span>
          </span>
          <span>
            <span className="block text-muted">juros que faltam</span>
            <Amount value={summary.summary.totalInterest} className="font-medium" />
          </span>
        </div>
      )}
    </div>
  );
}

function LoansCard() {
  const loans = useLoans();
  const summaries = useLoanSummaries();
  const byId = new Map(summaries.data?.loans.map((s) => [s.loanId, s]));
  const total = loans.data ? sum(loans.data.map((l) => l.outstanding)) : null;
  return (
    <Card title="Financiamentos" hint={total && loans.data!.length > 0 ? <>devendo <Amount value={total} /></> : undefined}>
      {summaries.isError && <SummariesDown />}
      {loans.data?.length === 0 && <Empty>Nenhum financiamento. Mande o contrato ou o demonstrativo ao Claude.</Empty>}
      <div className="flex flex-col gap-3">
        {loans.data?.map((loan) => <LoanCard key={loan.loanId} loan={loan} summary={byId.get(loan.loanId)} />)}
      </div>
      <AskRow>
        <AskClaude prompt="Segue o demonstrativo do meu financiamento; cadastre: ">Cadastrar financiamento</AskClaude>
        <AskClaude prompt="Segue o demonstrativo novo do financiamento; atualize o saldo devedor: ">
          Atualizar saldo devedor
        </AskClaude>
      </AskRow>
      <p className="text-[12.5px] text-muted">
        A tabela parte do último saldo devedor informado, com a TR em zero: atualize com o demonstrativo de tempos em
        tempos.
      </p>
    </Card>
  );
}

// ---------- Simulação de amortização extra ----------

const modes = { term: "Diminuir o prazo", installment: "Diminuir a parcela" } as const;
type Mode = keyof typeof modes;
const payers = { cash: "Com dinheiro", fgts: "Com o FGTS" } as const;

function Simulator() {
  const summaries = useLoanSummaries();
  const accounts = useAccountSummaries();
  const loans = (summaries.data?.loans ?? []).filter((l) => l.summary);
  const [loanId, setLoanId] = useState("");
  const [amount, setAmount] = useState(20_000);
  const [ahead, setAhead] = useState(1);
  const [mode, setMode] = useState<Mode>("term");
  const [payer, setPayer] = useState<keyof typeof payers>("cash");
  const loan = loans.find((l) => l.loanId === loanId) ?? loans[0];
  const fgts = sum(accounts.data?.accounts.filter((a) => a.type === "fgts").map((a) => a.balance) ?? []);
  const max = loan ? Math.max(1_000, Math.ceil(Number(loan.outstanding) / 1_000) * 1_000) : 100_000;
  const value = Math.min(amount, max);
  const month = monthAhead(ahead);

  // Relida a cada mudança dos controles; o resultado anterior fica na tela até o novo chegar.
  const simulation = useQuery({
    queryKey: ["analytics", "simulation", loan?.loanId, value, month, mode],
    queryFn: () =>
      api.get<PrepaymentSimulation>(
        `/api/analytics/loans/${loan!.loanId}/simulation?${new URLSearchParams({ amount: reais(value), month, mode })}`,
      ),
    enabled: loan !== undefined && value > 0,
    placeholderData: keepPreviousData,
    retry: false,
  });
  const result = simulation.data;

  return (
    <Card title="Simular amortização extra" hint="arraste e veja quanto de juros deixa de pagar">
      {loans.length === 0 ? (
        <Empty>Com um financiamento cadastrado, a simulação aparece aqui.</Empty>
      ) : (
        <div className="flex flex-col gap-4">
          {loans.length > 1 && (
            <Toggle
              label="Financiamento"
              options={Object.fromEntries(loans.map((l) => [l.loanId, l.name]))}
              value={loan?.loanId ?? ""}
              onChange={setLoanId}
              stretch={false}
            />
          )}
          <Toggle label="De onde vem o dinheiro" options={payers} value={payer} onChange={setPayer} />
          <Slider
            label="Valor"
            min={1_000}
            max={max}
            step={1_000}
            value={value}
            onChange={setAmount}
            display={<Amount value={reais(value)} />}
            hint={
              payer === "fgts" ? (
                <>
                  saldo do FGTS: <Amount value={fgts} />
                  {toCents(reais(value)) > toCents(fgts) && " · passa do saldo informado"} · no SFH, o FGTS amortiza a cada 2
                  anos
                </>
              ) : undefined
            }
          />
          <Slider
            label="Quando"
            min={1}
            max={60}
            value={ahead}
            onChange={setAhead}
            display={capitalized(monthName(month))}
          />
          <Toggle label="O que reduzir" options={modes} value={mode} onChange={setMode} />

          {simulation.isError && <Notice>{simulation.error.message}</Notice>}
          {result && (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Tile
                label="Juros que deixa de pagar"
                value={<Amount value={result.interestSaved} className="text-accent" />}
                detail={`amortizando ${money(result.applied)}`}
              />
              {result.mode === "term" ? (
                <Tile
                  label={`${result.monthsSaved} parcela(s) a menos`}
                  value={result.scenario.payoff ? capitalized(monthName(result.scenario.payoff)) : "—"}
                  detail={`em vez de ${result.baseline.payoff ? monthName(result.baseline.payoff) : "—"}`}
                />
              ) : (
                <Tile
                  label="Parcela seguinte"
                  value={result.paymentAfter ? <Amount value={result.paymentAfter} /> : "quitado"}
                  detail={
                    result.paymentBefore && result.paymentAfter ? (
                      <>
                        era <Amount value={result.paymentBefore} /> · {money(subtract(result.paymentBefore, result.paymentAfter))} a
                        menos
                      </>
                    ) : undefined
                  }
                />
              )}
            </div>
          )}
          <AskRow>
            <AskClaude prompt={`Vale a pena amortizar ${money(reais(value))} do financiamento ${loan?.name ?? ""} em ${monthName(month)}? Compare reduzir o prazo e a parcela.`}>
              Perguntar ao Claude
            </AskClaude>
          </AskRow>
        </div>
      )}
    </Card>
  );
}

export function Planning() {
  return (
    <>
      <ProjectionSection />
      <Split>
        <LoansCard />
        <Simulator />
      </Split>
      <SalariesCard />
    </>
  );
}
