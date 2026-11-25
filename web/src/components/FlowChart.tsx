// Receitas e gastos mês a mês, em barras lado a lado, em SVG. Passar o mouse
// (ou tocar) num mês mostra os dois valores e a sobra; clicar escolhe o mês.
// As alturas são ponto flutuante de propósito: é desenho, e não dinheiro.
import { useState } from "react";

import { Amount, cn } from "@/components/ui";
import { capitalized, isNegative, monthName, subtract } from "@/lib/format";

export interface FlowMonth {
  month: string; // "2026-11"
  income: string;
  expenses: string;
}

const short = ["jan", "fev", "mar", "abr", "mai", "jun", "jul", "ago", "set", "out", "nov", "dez"];

export function FlowChart({
  months,
  selected,
  onSelect,
}: {
  months: FlowMonth[];
  selected?: string;
  onSelect?: (month: string) => void;
}) {
  const [hover, setHover] = useState<string | null>(null);
  const high = Math.max(1, ...months.flatMap((m) => [Number(m.income), Number(m.expenses)]));
  const focus = months.find((m) => m.month === (hover ?? selected)) ?? months.at(-1);
  const net = focus ? subtract(focus.income, focus.expenses) : null;

  return (
    <div className="flex flex-col gap-3">
      {focus && net && (
        <div className="flex flex-wrap items-baseline gap-x-5 gap-y-1 text-[13.5px]">
          <span className="font-semibold">{capitalized(monthName(focus.month))}</span>
          <span className="inline-flex items-center gap-1.5">
            <i className="size-2.5 rounded-sm bg-accent" /> receitas <Amount value={focus.income} />
          </span>
          <span className="inline-flex items-center gap-1.5">
            <i className="size-2.5 rounded-sm bg-bad" /> gastos <Amount value={focus.expenses} />
          </span>
          <span className={isNegative(net) ? "text-bad" : "text-accent"}>
            {isNegative(net) ? "faltou" : "sobrou"} <Amount value={net.replace("-", "")} />
          </span>
        </div>
      )}
      <div className="flex h-[150px] items-end gap-2" role="img" aria-label="Receitas e gastos por mês">
        {months.map((m) => {
          const [year, index] = m.month.split("-");
          const active = (hover ?? selected) === m.month;
          return (
            <button
              key={m.month}
              type="button"
              onMouseEnter={() => setHover(m.month)}
              onMouseLeave={() => setHover(null)}
              onFocus={() => setHover(m.month)}
              onBlur={() => setHover(null)}
              onClick={() => onSelect?.(m.month)}
              aria-label={`${monthName(m.month)}: receitas ${m.income}, gastos ${m.expenses}`}
              className={cn(
                "flex h-full min-w-0 flex-1 flex-col items-center justify-end gap-1 rounded-lg px-1 pt-1 transition-colors",
                active ? "bg-surface-2" : "hover:bg-surface-2/60",
              )}
            >
              <span className="flex h-full w-full items-end justify-center gap-1">
                <span
                  className="w-full max-w-4 rounded-t bg-accent transition-all duration-300"
                  style={{ height: `${(Number(m.income) / high) * 100}%`, minHeight: Number(m.income) > 0 ? 2 : 0 }}
                />
                <span
                  className="w-full max-w-4 rounded-t bg-bad transition-all duration-300"
                  style={{ height: `${(Number(m.expenses) / high) * 100}%`, minHeight: Number(m.expenses) > 0 ? 2 : 0 }}
                />
              </span>
              <span className={cn("text-[11.5px]", active ? "text-ink" : "text-muted")}>
                {short[Number(index) - 1]}
                {index === "01" && <span className="text-muted">/{year!.slice(2)}</span>}
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
