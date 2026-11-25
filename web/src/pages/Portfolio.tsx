// Carteira (ADR-033): os investimentos e as contas, para ver. Criar conta,
// transferir e informar saldo é com o Claude.
import { AskClaude, AskRow } from "@/components/ClaudeDrawer";
import { InvestmentsHero } from "@/components/Hero";
import { AssetMark } from "@/components/icons";
import {
  Amount,
  Bar,
  Card,
  Change,
  Chip,
  DualAmount,
  Empty,
  Notice,
  numeric,
  SummariesDown,
  Table,
  Tile,
} from "@/components/ui";
import type { Account } from "@/lib/api";
import { byValue, decimal, instant, isNegative, percent, ratio, subtract } from "@/lib/format";
import { accountTypes } from "@/lib/labels";
import { useAccounts, useHoldings, useNetWorth } from "@/lib/queries";

const typeTone: Record<string, string> = {
  checking: "bg-accent",
  savings: "bg-series-5",
  brokerage: "bg-series-2",
  credit_card: "bg-warn",
  fgts: "bg-series-3",
  pension: "bg-series-4",
  loan: "bg-bad",
};

/** Uma conta em cartão: o saldo em destaque e o que cada tipo tem de próprio. */
function AccountCard({ account }: { account: Account }) {
  const debt = isNegative(account.available);
  const used = account.type === "credit_card" ? subtract("0", account.available) : null;
  return (
    <div className="flex flex-col gap-3 rounded-2xl bg-surface p-4 shadow-[0_1px_2px_rgba(0,0,0,0.04),0_0_0_1px_var(--line)]">
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-2 text-[12.5px] text-muted">
          <i className={`size-2.5 rounded-full ${typeTone[account.type] ?? "bg-muted"}`} />
          {accountTypes[account.type] ?? account.type}
        </span>
        {account.trackingMode === "balance_snapshot" && <Chip>saldo informado</Chip>}
      </div>
      <div>
        <div className="truncate font-semibold">{account.name}</div>
        {account.institution && <div className="truncate text-[12.5px] text-muted">{account.institution}</div>}
      </div>
      <Amount
        value={account.available}
        className={`font-display text-[22px] leading-none font-semibold ${debt ? "text-bad" : ""}`}
      />
      {used && account.type === "credit_card" && (
        <div className="flex flex-col gap-1">
          <Bar fraction={Math.max(0, ratio(used, account.creditLimit))} tone="accent" />
          <span className="text-[12px] text-muted">
            usado <Amount value={isNegative(used) ? "0" : used} /> de <Amount value={account.creditLimit} />
          </span>
        </div>
      )}
      {!isNegative(account.reserved) && account.reserved !== "0.00" && (
        <span className="text-[12px] text-muted">
          <Amount value={account.reserved} /> reservado em ordens
        </span>
      )}
      {account.type === "loan" && <span className="text-[12px] text-muted">saldo devedor · detalhes no Planejamento</span>}
    </div>
  );
}

export function Portfolio() {
  const accounts = useAccounts();
  const holdings = useHoldings();
  const worth = useNetWorth().data;

  const data = holdings.data;
  const positions = [...(data?.holdings ?? [])].sort(byValue((h) => h.marketValue));

  return (
    <>
      {data && (
        <InvestmentsHero marketValue={data.marketValue} marketValueUsd={data.marketValueUsd} invested={data.invested} />
      )}

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <Tile label="Ativos" value={worth ? <Amount value={worth.assets} /> : "—"} detail="Saldos positivos mais a carteira" />
        <Tile
          label="Dívidas"
          value={worth ? <Amount value={worth.debts} className={isNegative(worth.debts) ? "text-bad" : ""} /> : "—"}
          detail="Cartão e financiamentos"
        />
        <Tile label="Patrimônio" value={worth ? <Amount value={worth.total} /> : "—"} detail="Ativos menos dívidas" />
      </div>

      <Card
        title="Posições"
        hint={
          data?.usd
            ? `Em dólar, pela cotação de R$ ${decimal(data.usd.rate)} (${instant(data.usd.quotedAt)}); em reais, menor`
            : "Preço médio calculado a partir das suas ordens, com as taxas"
        }
      >
        {holdings.isError && <SummariesDown />}
        {data && positions.length === 0 && (
          <>
            <Empty>Nenhuma posição ainda.</Empty>
            <AskRow>
              <AskClaude prompt="Compre R$ 100 de BTC na minha corretora.">Comprar BTC</AskClaude>
              <AskClaude prompt="Compre R$ 100 de ETH na minha corretora.">Comprar ETH</AskClaude>
            </AskRow>
          </>
        )}
        {positions.length > 0 && (
          <Table
            head={
              <tr>
                <th>Ativo</th>
                <th className={numeric}>Quantidade</th>
                <th className={numeric}>Preço atual</th>
                <th className={numeric}>Valor</th>
                <th className={numeric}>Preço médio</th>
                <th className={numeric}>Resultado</th>
                <th className={numeric}>Peso</th>
              </tr>
            }
          >
            {positions.map((holding) => {
              const weight = ratio(holding.marketValue, data!.marketValue);
              return (
                <tr key={holding.accountId + holding.symbol}>
                  <td>
                    <span className="flex items-center gap-3">
                      <AssetMark symbol={holding.symbol} />
                      <span>
                        <b className="block">{holding.symbol}</b>
                        {holding.priceAt && (
                          <span className="block text-[12.5px] text-muted">cotação de {instant(holding.priceAt)}</span>
                        )}
                      </span>
                    </span>
                  </td>
                  <td className={numeric}>
                    <span className="sensitive">{decimal(holding.quantity)}</span>
                  </td>
                  <td className={numeric}>
                    {holding.price ? <DualAmount usd={holding.priceUsd} brl={holding.price} /> : "—"}
                  </td>
                  <td className={numeric}>
                    <DualAmount usd={holding.marketValueUsd} brl={holding.marketValue} />
                  </td>
                  <td className={numeric}>
                    <Amount value={holding.avgCost} className="text-muted" />
                  </td>
                  <td className={numeric}>
                    {holding.result ? (
                      <Change
                        amount={holding.result}
                        fraction={ratio(holding.result, holding.invested)}
                        className="justify-end text-[13px]"
                      />
                    ) : (
                      <Chip>sem cotação</Chip>
                    )}
                  </td>
                  <td className={numeric}>
                    {percent(weight)}
                    <span className="ml-2 inline-block w-14 align-middle">
                      <Bar fraction={weight} tone="muted" />
                    </span>
                  </td>
                </tr>
              );
            })}
          </Table>
        )}
      </Card>

      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-baseline justify-between gap-3">
          <h2 className="text-[15px] font-semibold">Contas</h2>
          <AskRow>
            <AskClaude prompt="Crie uma conta: ">Criar conta</AskClaude>
            <AskClaude prompt="Transfira entre as minhas contas: ">Transferir</AskClaude>
            <AskClaude prompt="Segue o extrato do meu FGTS; atualize o saldo: ">Atualizar FGTS</AskClaude>
          </AskRow>
        </div>
        {accounts.isError && <Notice>{accounts.error.message}</Notice>}
        {accounts.data?.length === 0 && <Empty>Nenhuma conta ainda. Peça ao Claude para criar a primeira.</Empty>}
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {accounts.data?.map((account) => <AccountCard key={account.accountId} account={account} />)}
        </div>
      </section>
    </>
  );
}
