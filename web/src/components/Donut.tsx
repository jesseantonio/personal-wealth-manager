// Gráfico de rosca em SVG, com a legenda ao lado: passar o mouse (ou tocar)
// numa fatia ou na legenda destaca as duas e mostra o valor no centro. As
// coordenadas são ponto flutuante de propósito: é desenho, e não dinheiro.
import { type ReactNode, useState } from "react";

import { cn } from "@/components/ui";
import { percent } from "@/lib/format";

export interface Slice {
  key: string;
  label: string;
  /** O tamanho da fatia (proporção). O valor de verdade vai em amount. */
  value: number;
  amount: ReactNode;
  color: string;
}

/** As cores das fatias, na ordem. */
export const sliceColors = [
  "var(--accent)",
  "var(--series-2)",
  "var(--series-3)",
  "var(--series-4)",
  "var(--series-5)",
  "var(--warn)",
  "var(--muted)",
];

const R = 42;
const C = 2 * Math.PI * R;

export function Donut({
  slices,
  label,
  center,
  onSelect,
}: {
  slices: Slice[];
  /** O que o gráfico mostra, para quem usa leitor de tela. */
  label: string;
  /** O que fica no centro quando nada está destacado. */
  center: { title: string; value: ReactNode };
  /** Clicar numa fatia ou na legenda. */
  onSelect?: (key: string) => void;
}) {
  const [hover, setHover] = useState<string | null>(null);
  const total = slices.reduce((acc, s) => acc + Math.max(s.value, 0), 0);
  const shown = slices.find((s) => s.key === hover);
  // Um pequeno espaço entre as fatias, só quando há mais de uma.
  const gap = slices.length > 1 ? 1.2 : 0;

  let offset = 0;
  const arcs = slices.map((slice) => {
    const length = total > 0 ? (Math.max(slice.value, 0) / total) * C : 0;
    const arc = { slice, dash: Math.max(length - gap, 0), offset };
    offset += length;
    return arc;
  });

  return (
    <div className="grid grid-cols-1 items-center gap-5 sm:grid-cols-[180px_minmax(0,1fr)]">
      <div className="relative mx-auto size-[180px]">
        <svg viewBox="0 0 100 100" role="img" aria-label={label} className="size-full -rotate-90">
          <circle cx="50" cy="50" r={R} fill="none" stroke="var(--surface-2)" strokeWidth="11" />
          {arcs.map(({ slice, dash, offset: start }) => (
            <circle
              key={slice.key}
              cx="50"
              cy="50"
              r={R}
              fill="none"
              stroke={slice.color}
              strokeWidth={hover === slice.key ? 14 : 11}
              strokeDasharray={`${dash} ${C - dash}`}
              strokeDashoffset={-start}
              opacity={hover && hover !== slice.key ? 0.35 : 1}
              className="cursor-pointer transition-all duration-200"
              onMouseEnter={() => setHover(slice.key)}
              onMouseLeave={() => setHover(null)}
              onClick={() => onSelect?.(slice.key)}
            />
          ))}
        </svg>
        <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-6 text-center">
          <span className="text-[12px] text-muted">{shown ? shown.label : center.title}</span>
          <span className="font-display text-[17px] leading-tight font-semibold">{shown ? shown.amount : center.value}</span>
          {shown && total > 0 && <span className="text-[12px] text-muted">{percent(shown.value / total)}</span>}
        </div>
      </div>
      <ul className="flex flex-col gap-1">
        {slices.map((slice) => (
          <li key={slice.key}>
            <button
              type="button"
              onMouseEnter={() => setHover(slice.key)}
              onMouseLeave={() => setHover(null)}
              onFocus={() => setHover(slice.key)}
              onBlur={() => setHover(null)}
              onClick={() => onSelect?.(slice.key)}
              className={cn(
                "grid w-full grid-cols-[12px_minmax(0,1fr)_auto_52px] items-center gap-2.5 rounded-lg px-2 py-1.5 text-left text-[13.5px] transition-colors",
                hover === slice.key ? "bg-surface-2" : "hover:bg-surface-2/60",
              )}
            >
              <span className="size-2.5 rounded-full" style={{ background: slice.color }} />
              <span className="truncate">{slice.label}</span>
              <span className="tabular-nums">{slice.amount}</span>
              <span className="text-right text-muted tabular-nums">
                {total > 0 ? percent(Math.max(slice.value, 0) / total) : "—"}
              </span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}
