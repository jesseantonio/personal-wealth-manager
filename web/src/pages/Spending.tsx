// Gastos (ADR-033): para ver e explorar. Lançar, importar extrato e cadastrar
// assinatura é com o Claude, pelos botões "pedir ao Claude".
import { useState } from "react";
import { useSearchParams } from "react-router";

import { AskClaude, AskRow } from "@/components/ClaudeDrawer";
import { Donut, type Slice, sliceColors } from "@/components/Donut";
import { FlowChart } from "@/components/FlowChart";
import { Hero } from "@/components/Hero";
import * as Icons from "@/components/icons";
import { Amount, Card, Chip, cn, Empty, IconButton, ListRow, numeric, Split, SummariesDown, Table, Tile, Toggle } from "@/components/ui";
import type { Transaction } from "@/lib/api";
import { capitalized, date, isNegative, monthName, percent, ratio, subtract, today } from "@/lib/format";
import { pick, useAccounts, useSpending, useSpendingHistory, useSubscriptions, useTransactions } from "@/lib/queries";

const kinds: Record<Transaction["kind"], string> = {
  income: "Receita",
  expense: "Gasto",
  transfer_in: "Transferência recebida",
  transfer_out: "Transferência enviada",
};

const monthRe = /^\d{4}-(0[1-9]|1[0-2])$/;

/** O mês ao lado ("2026-11" e 1 dão "2026-12"). */
function shift(month: string, by: number): string {
  const [year, index] = month.split("-").map(Number) as [number, number];
  const d = new Date(year, index - 1 + by, 1);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
}

function Subscriptions() {
  const subscriptions = useSubscriptions();
  const accounts = useAccounts();
  const data = subscriptions.data;
  return (
    <Card title="Assinaturas" hint={data ? <>por mês: <Amount value={data.monthlyTotal} /></> : undefined}>
      {data?.subscriptions.length === 0 && <Empty>Nenhuma assinatura cadastrada.</Empty>}
      <div className="flex flex-col">
        {data?.subscriptions.map((s) => (
          <ListRow
            key={s.subscriptionId}
            title={s.name}
            detail={`dia ${s.billingDay} · ${accounts.data?.find((a) => a.accountId === s.accountId)?.name ?? "conta"} · ${s.category}`}
          >
            <Amount value={s.amount} className="font-medium" />
          </ListRow>
        ))}
      </div>
      <AskRow>
        <AskClaude prompt="Cadastre a assinatura: ">Nova assinatura</AskClaude>
        <AskClaude prompt="Cancele a assinatura: ">Cancelar uma</AskClaude>
      </AskRow>
    </Card>
  );
}

export function Spending() {
  const [params, setParams] = useSearchParams();
  const asked = params.get("mes");
  const current = today().slice(0, 7);
  const month = asked && monthRe.test(asked) ? asked : current;
  const setMonth = (m: string) => setParams(m === current ? {} : { mes: m }, { replace: true });

  const accounts = useAccounts();
  const spending = useSpending(month);
  const history = useSpendingHistory(6);
  const ledger = accounts.data?.filter((account) => account.trackingMode === "transactions") ?? [];
  const [chosen, setChosen] = useState("");
  const [category, setCategory] = useState<string | null>(null);
  const account = pick(ledger, chosen);
  const transactions = useTransactions(account?.accountId ?? null);

  const data = spending.data;
  const saved = data ? subtract(data.totalIncome, data.totalExpenses) : null;
  const title = monthName(month);

  const slices: Slice[] =
    data?.expenses.map((item, i) => ({
      key: item.category,
      label: item.category,
      value: Number(item.total),
      amount: <Amount value={item.total} />,
      color: sliceColors[i % sliceColors.length]!,
    })) ?? [];

  // O extrato da conta escolhida, no mês, e na categoria clicada.
  const entries = (transactions.data ?? []).filter(
    (t) => t.occurredOn.startsWith(month) && (category === null || t.category === category),
  );

  return (
    <>
      <div className="flex flex-wrap items-end justify-between gap-4">
        <Hero
          label={`Gastos em ${title}`}
          value={data ? <Amount value={data.totalExpenses} /> : "—"}
          below={
            data && (
              <span className="text-muted">
                {data.expenses.length} {data.expenses.length === 1 ? "categoria" : "categorias"} · transferências não entram
              </span>
            )
          }
        />
        <div className="flex items-center gap-1 rounded-full bg-surface p-1 shadow-[0_0_0_1px_var(--line)]">
          <IconButton label="Mês anterior" onClick={() => setMonth(shift(month, -1))}>
            ‹
          </IconButton>
          <span className="min-w-36 text-center text-[14px] font-medium">{capitalized(title)}</span>
          <IconButton label="Mês seguinte" onClick={() => setMonth(shift(month, 1))} disabled={month >= current}>
            ›
          </IconButton>
        </div>
      </div>
      {spending.isError && <SummariesDown />}

      <AskRow>
        <AskClaude prompt="Registre um gasto: ">Lançar gasto</AskClaude>
        <AskClaude prompt="Registre uma receita: ">Lançar receita</AskClaude>
        <AskClaude prompt="Importe este extrato OFX na conta certa (o arquivo vai anexado).">Importar extrato OFX</AskClaude>
        <AskClaude prompt={`Onde eu mais gastei em ${title}, e o que dá para cortar?`}>Onde cortar?</AskClaude>
      </AskRow>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <Tile label={`Receitas em ${title}`} value={data ? <Amount value={data.totalIncome} /> : "—"} />
        <Tile label="Gastos" value={data ? <Amount value={data.totalExpenses} /> : "—"} />
        <Tile
          label="Sobrou"
          value={saved ? <Amount value={saved} className={isNegative(saved) ? "text-bad" : "text-accent"} /> : "—"}
          detail={data && saved && !isNegative(saved) ? `${percent(ratio(saved, data.totalIncome))} da receita` : undefined}
        />
      </div>

      <Split>
        <Card title="Gastos por categoria" hint="clique numa categoria para filtrar os lançamentos">
          {data?.expenses.length === 0 && <Empty>Nenhum gasto lançado neste mês.</Empty>}
          {slices.length > 0 && (
            <Donut
              label={`Gastos por categoria em ${title}`}
              slices={slices}
              center={{ title: "gastos", value: <Amount value={data!.totalExpenses} /> }}
              onSelect={(key) => setCategory(category === key ? null : key)}
            />
          )}
        </Card>
        <Card title="Últimos 6 meses" hint="clique num mês para abrir">
          {history.data && <FlowChart months={history.data} selected={month} onSelect={setMonth} />}
        </Card>
      </Split>

      <Split>
        <Card
          title="Lançamentos"
          hint={
            category ? (
              <button type="button" onClick={() => setCategory(null)} className="inline-flex items-center gap-1 hover:text-ink">
                <Chip tone="good">{category}</Chip> limpar filtro
              </button>
            ) : (
              title
            )
          }
        >
          {ledger.length > 1 && (
            <div className="overflow-x-auto">
              <Toggle
                label="Conta"
                options={Object.fromEntries(ledger.map((a) => [a.accountId, a.name]))}
                value={account?.accountId ?? ""}
                onChange={setChosen}
                stretch={false}
              />
            </div>
          )}
          {ledger.length === 0 && <Empty>Nenhuma conta com extrato ainda.</Empty>}
          {transactions.data && entries.length === 0 && ledger.length > 0 && (
            <Empty>Nenhum lançamento {category ? `de ${category} ` : ""}nesta conta em {title}.</Empty>
          )}
          {entries.length > 0 && (
            <Table
              head={
                <tr>
                  <th>Data</th>
                  <th>Descrição</th>
                  <th>Categoria</th>
                  <th className={numeric}>Valor</th>
                </tr>
              }
            >
              {entries.map((entry) => {
                const incoming = entry.kind === "income" || entry.kind === "transfer_in";
                const transfer = entry.kind.startsWith("transfer");
                return (
                  <tr key={entry.transactionId}>
                    <td className="tabular-nums">{date(entry.occurredOn)}</td>
                    <td>{entry.description || kinds[entry.kind]}</td>
                    <td>
                      {transfer ? (
                        <Chip>transferência</Chip>
                      ) : (
                        <button
                          type="button"
                          className={cn("hover:underline", category === entry.category && "font-semibold")}
                          onClick={() => setCategory(entry.category ?? null)}
                        >
                          {entry.category}
                        </button>
                      )}
                    </td>
                    <td className={numeric + (transfer ? "" : incoming ? " text-accent" : " text-bad")}>
                      {incoming ? "+" : "−"}
                      <Amount value={entry.amount} />
                    </td>
                  </tr>
                );
              })}
            </Table>
          )}
          {transactions.data && transactions.data.length >= 200 && (
            <p className="flex items-center gap-1.5 text-[12.5px] text-muted">
              <Icons.Receipt /> mostrando os 200 lançamentos mais recentes da conta
            </p>
          )}
        </Card>
        <Subscriptions />
      </Split>
    </>
  );
}
