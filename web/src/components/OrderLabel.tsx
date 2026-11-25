import { Amount } from "@/components/ui";
import type { Order } from "@/lib/api";
import { decimal } from "@/lib/format";

/** "Compra BTC · R$ 100,00" ou "Venda BTC · 0,001", com o valor escondível. */
export function OrderLabel({ order }: { order: Pick<Order, "side" | "symbol" | "amount" | "quantity"> }) {
  return order.side === "buy" ? (
    <>
      Compra {order.symbol} · <Amount value={order.amount ?? "0"} />
    </>
  ) : (
    <>
      Venda {order.symbol} · <span className="sensitive">{decimal(order.quantity ?? "0")}</span>
    </>
  );
}
