// Gráfico de área em SVG, como no painel de referência: a linha do valor, um
// degradê embaixo e nenhuma grade. Sem biblioteca de gráficos.
// As coordenadas são ponto flutuante de propósito: é desenho, e não dinheiro.
import { useId, useState } from "react";

export interface Point {
  label: string;
  /** A altura do ponto no gráfico. */
  value: number;
  /** O valor como a tela o mostra, já formatado a partir do texto da API. */
  text: string;
}

const W = 720;
const H = 240;
const TOP = 16;
const BOTTOM = 26;

export function LineChart({
  points,
  label,
  tone = "up",
  baseline,
}: {
  points: Point[];
  /** O que o gráfico mostra, para quem usa leitor de tela. */
  label: string;
  /** A cor da linha: verde se o valor subiu no período, vermelho se caiu. */
  tone?: "up" | "down";
  /** Uma linha de referência tracejada, um valor por ponto (o que foi investido, no backtest). */
  baseline?: number[];
}) {
  const [hover, setHover] = useState<number | null>(null);
  const gradient = useId();
  const values = [...points.map((p) => p.value), ...(baseline ?? [])];
  let low = Math.min(...values);
  let high = Math.max(...values);
  // Uma folga em cima e embaixo, para a linha não encostar nas bordas; e uma
  // faixa mínima, para uma linha quase reta não virar um serrote.
  const span = Math.max(high - low, Math.abs(high) * 0.002, 1);
  low -= span * 0.15;
  high += span * 0.15;

  const last = points.length - 1;
  const x = (i: number) => (last === 0 ? W / 2 : (i * W) / last);
  const y = (value: number) => TOP + ((high - value) / (high - low)) * (H - TOP - BOTTOM);
  const path = points.map((p, i) => `${i ? "L" : "M"}${x(i).toFixed(1)} ${y(p.value).toFixed(1)}`).join(" ");
  const color = tone === "up" ? "var(--accent)" : "var(--bad)";

  function at(clientX: number, svg: SVGSVGElement) {
    const box = svg.getBoundingClientRect();
    const position = ((clientX - box.left) / box.width) * W;
    setHover(Math.max(0, Math.min(last, Math.round((position / W) * last))));
  }

  const shown = hover === null ? null : points[hover];
  return (
    <div>
      <div className="relative">
      <svg
        viewBox={`0 0 ${W} ${H}`}
        role="img"
        aria-label={label}
        preserveAspectRatio="none"
        className="block h-[220px] w-full overflow-visible md:h-[260px]"
        onMouseMove={(e) => at(e.clientX, e.currentTarget)}
        onMouseLeave={() => setHover(null)}
        onTouchStart={(e) => e.touches[0] && at(e.touches[0].clientX, e.currentTarget)}
        onTouchMove={(e) => e.touches[0] && at(e.touches[0].clientX, e.currentTarget)}
        onTouchEnd={() => setHover(null)}
      >
        <defs>
          <linearGradient id={gradient} x1="0" x2="0" y1="0" y2="1">
            <stop offset="0%" stopColor={color} stopOpacity="0.22" />
            <stop offset="100%" stopColor={color} stopOpacity="0" />
          </linearGradient>
        </defs>
        <path d={`${path} L${x(last)} ${H - BOTTOM} L${x(0)} ${H - BOTTOM} Z`} fill={`url(#${gradient})`} />
        <path
          d={path}
          fill="none"
          stroke={color}
          strokeWidth={1.75}
          strokeLinejoin="round"
          strokeLinecap="round"
          vectorEffect="non-scaling-stroke"
        />
        {baseline && baseline.length === points.length && (
          <path
            d={baseline.map((v, i) => `${i ? "L" : "M"}${x(i).toFixed(1)} ${y(v).toFixed(1)}`).join(" ")}
            fill="none"
            stroke="var(--muted)"
            strokeWidth={1.25}
            strokeDasharray="5 4"
            vectorEffect="non-scaling-stroke"
          />
        )}
        {hover !== null && shown && (
          <line
            x1={x(hover)}
            x2={x(hover)}
            y1={TOP}
            y2={H - BOTTOM}
            stroke="var(--muted)"
            strokeDasharray="3 3"
            vectorEffect="non-scaling-stroke"
          />
        )}
      </svg>
      {hover !== null && shown && (
        <>
          <span
            className="pointer-events-none absolute size-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-surface"
            style={{
              left: `${(x(hover) / W) * 100}%`,
              top: `${(y(shown.value) / H) * 100}%`,
              background: color,
            }}
          />
          <div
            className="sensitive pointer-events-none absolute top-0 -translate-x-1/2 rounded-xl bg-ink px-3 py-1.5 text-[12px] leading-snug whitespace-nowrap text-bg tabular-nums shadow-lg"
            style={{ left: `${Math.min(86, Math.max(14, (x(hover) / W) * 100))}%` }}
          >
            <b className="font-semibold">{shown.text}</b>
            <br />
            <span className="opacity-75">{shown.label}</span>
          </div>
        </>
      )}
      </div>
      <div className="mt-1 flex justify-between text-[12px] text-muted tabular-nums">
        <span>{points[0]?.label}</span>
        <span>{points[last]?.label}</span>
      </div>
    </div>
  );
}
