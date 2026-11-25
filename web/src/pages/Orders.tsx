// Ordens (ADR-033): as cotações ao vivo, a ordem acompanhada passo a passo e o
// histórico. Comprar e vender é com o Claude, e a ordem só sai com a confirmação.
import { type ReactNode, useState } from "react";

import { AskClaude, AskRow } from "@/components/ClaudeDrawer";
import { AssetMark } from "@/components/icons";
import { OrderLabel } from "@/components/OrderLabel";
import { Amount, Card, Change, Chip, DualAmount, Empty, Notice, numeric, Table } from "@/components/ui";
import { activeStatuses } from "@/lib/api";
import { decimal, instant } from "@/lib/format";
import { failureReasons, orderStatuses, quoteSource } from "@/lib/labels";
import { useAssets, useHoldings, useOrder, useOrders, usePrices } from "@/lib/queries";

/** A ordem acompanhada continua a mesma ao trocar de tela e voltar. */
const trackedKey = "carteira-ordem";

function useTracked(): [string | null, (orderId: string) => void] {
  const [tracked, setTracked] = useState<string | null>(() => {
    try {
      return sessionStorage.getItem(trackedKey);
    } catch {
      return null;
    }
  });
  return [
    tracked,
    (orderId) => {
      setTracked(orderId);
      try {
        sessionStorage.setItem(trackedKey, orderId);
      } catch {
        // Sem armazenamento: a ordem é acompanhada só enquanto a tela está aberta.
      }
    },
  ];
}

/** A ordem que acabou de ser pedida, relida até a saga terminar. */
function Tracker({ orderId }: { orderId: string }) {
  const order = useOrder(orderId);
  const data = order.data;

  if (order.isError) return <Notice>Não foi possível consultar a ordem: {order.error.message}</Notice>;
  if (!data) return <Empty>Consultando a ordem…</Empty>;

  const status = orderStatuses[data.status];
  const reason = data.failureReason && failureReasons[data.failureReason];
  return (
    <div
      className={
        "flex flex-col gap-3 rounded-2xl border-[1.5px] bg-surface p-5 " +
        (data.status === "executed" ? "border-accent" : activeStatuses.has(data.status) ? "border-warn" : "border-line")
      }
      aria-live="polite"
    >
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1.5">
        <span className="font-display text-[22px] font-semibold"><OrderLabel order={data} /></span>
        <Chip tone={status.tone}>{status.label}</Chip>
      </div>
      <p className="text-[14px]">
        {status.meaning}
        {reason && ` Motivo: ${reason}.`}
      </p>
      <dl className="grid grid-cols-2 gap-x-4 gap-y-2.5 text-[13.5px] lg:grid-cols-4">
        <Detail label="Pedida em">{instant(data.createdAt)}</Detail>
        <Detail label="Quantidade executada">
          {data.executedQuantity ? `${decimal(data.executedQuantity)} ${data.symbol}` : "—"}
        </Detail>
        <Detail label="Preço">{data.executedPrice ? <Amount value={data.executedPrice} /> : "—"}</Detail>
        <Detail label="Valor e taxa">
          {data.executedAmount ? (
            <>
              <Amount value={data.executedAmount} /> + <Amount value={data.fees ?? "0"} />
            </>
          ) : (
            "—"
          )}
        </Detail>
        {data.reversalResult && (
          <Detail label="Resultado de desfazer a operação">
            <Change amount={data.reversalResult} />
          </Detail>
        )}
      </dl>
      <p className="font-mono text-[12px] text-muted">ordem {data.orderId}</p>
    </div>
  );
}

function Detail({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="text-[12.5px] text-muted">{label}</dt>
      <dd className="m-0 font-semibold tabular-nums">{children}</dd>
    </div>
  );
}

export function Orders() {
  const assets = useAssets();
  const prices = usePrices();
  const holdings = useHoldings();
  const orders = useOrders(50);
  const [tracked, setTracked] = useTracked();
  // Sem uma escolhida, acompanha a mais recente: a que o Claude acabou de pedir.
  const followed = tracked ?? orders.data?.[0]?.orderId ?? null;

  return (
    <>
      <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2.5 rounded-2xl bg-warn-soft px-5 py-3.5 text-[14px]">
        <b className="text-warn">Corretora simulada</b>
        <span>
          As ordens são executadas ao preço de mercado do momento numa corretora de teste, que demora e falha de
          propósito. Nenhum dinheiro real é movimentado. Para comprar ou vender, peça ao Claude: a ordem só sai quando
          você confirma.
        </span>
      </div>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        {assets.data?.map((asset) => {
          const price = prices.data?.find((p) => p.symbol === asset.symbol);
          const held = holdings.data?.holdings.filter((h) => h.symbol === asset.symbol) ?? [];
          const quantity = held.reduce((acc, h) => acc + Number(h.quantity), 0);
          return (
            <div
              key={asset.symbol}
              className="flex flex-col gap-3 rounded-2xl bg-surface p-5 shadow-[0_1px_2px_rgba(0,0,0,0.04),0_0_0_1px_var(--line)]"
            >
              <div className="flex items-center gap-3">
                <AssetMark symbol={asset.symbol} />
                <span className="min-w-0 flex-1">
                  <b className="block">{asset.symbol}</b>
                  <span className="block text-[12.5px] text-muted">{asset.name}</span>
                </span>
                {price && (
                  <span className="text-right">
                    <DualAmount usd={price.priceUsd ?? null} brl={price.price} />
                    <span className="block text-[11.5px] text-muted">
                      {quoteSource(price.source)} · {instant(price.quotedAt)}
                    </span>
                  </span>
                )}
              </div>
              {quantity > 0 && (
                <span className="text-[13px] text-muted">
                  na carteira: <span className="sensitive text-ink">{decimal(String(quantity))}</span> {asset.symbol}
                </span>
              )}
              <AskRow>
                <AskClaude prompt={`Compre R$ 100 de ${asset.symbol} na minha corretora.`}>Comprar {asset.symbol}</AskClaude>
                {quantity > 0 && (
                  <AskClaude prompt={`Venda metade do meu ${asset.symbol}.`}>Vender {asset.symbol}</AskClaude>
                )}
              </AskRow>
            </div>
          );
        })}
      </div>

      <Card title="Ordem em acompanhamento" hint="A API responde na hora, e a execução vem depois">
        {followed ? <Tracker orderId={followed} /> : <Empty>Quando houver uma ordem, cada passo dela aparece aqui.</Empty>}
      </Card>

      <Card title="Últimas ordens" hint="clique numa ordem para acompanhar">
        {orders.isError && <Notice>{orders.error.message}</Notice>}
        {orders.data?.length === 0 && <Empty>Nenhuma ordem ainda.</Empty>}
        {orders.data && orders.data.length > 0 && (
          <Table
            head={
              <tr>
                <th>Quando</th>
                <th>Ordem</th>
                <th>Estado</th>
                <th className={numeric}>Execução</th>
                <th className={numeric}>Taxa</th>
              </tr>
            }
          >
            {orders.data.map((order) => {
              const status = orderStatuses[order.status];
              const reason = order.failureReason && failureReasons[order.failureReason];
              return (
                <tr
                  key={order.orderId}
                  onClick={() => setTracked(order.orderId)}
                  className={"cursor-pointer hover:bg-surface-2/60" + (order.orderId === followed ? " bg-surface-2/60" : "")}
                >
                  <td className="tabular-nums">{instant(order.createdAt)}</td>
                  <td>
                    <OrderLabel order={order} />
                  </td>
                  <td>
                    <Chip tone={status.tone}>{status.label}</Chip>
                    {reason && <span className="mt-0.5 block text-[12.5px] text-muted">{reason}</span>}
                  </td>
                  <td className={numeric}>
                    {order.executedQuantity && order.executedPrice ? (
                      <>
                        {decimal(order.executedQuantity)} a <Amount value={order.executedPrice} />
                      </>
                    ) : (
                      "—"
                    )}
                    {order.reversalResult && (
                      <span className="block text-[12.5px] text-muted">
                        desfeita: <Amount value={order.reversalResult} />
                      </span>
                    )}
                  </td>
                  <td className={numeric}>{order.fees ? <Amount value={order.fees} /> : "—"}</td>
                </tr>
              );
            })}
          </Table>
        )}
      </Card>
    </>
  );
}
