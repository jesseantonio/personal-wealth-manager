import type { ReactNode } from "react";

import { Eye, EyeOff } from "@/components/icons";
import { Amount, Change, IconButton } from "@/components/ui";
import { ratio, subtract } from "@/lib/format";
import { usePrivacy } from "@/lib/privacy";

/** O número grande do topo, com o olho para esconder os valores. */
export function Hero({ label, value, below }: { label: string; value: ReactNode; below?: ReactNode }) {
  const [hidden, toggle] = usePrivacy();
  return (
    <div className="flex flex-col gap-1.5">
      <span className="text-[13.5px] text-muted">{label}</span>
      <div className="flex items-center gap-2">
        <span className="font-display text-[36px] leading-none font-semibold tracking-tight md:text-[44px]">{value}</span>
        <IconButton label={hidden ? "Mostrar os valores" : "Esconder os valores"} onClick={toggle}>
          {hidden ? <EyeOff /> : <Eye />}
        </IconButton>
      </div>
      {below && <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[14px]">{below}</div>}
    </div>
  );
}

/** A carteira de cripto a valor de mercado: em dólar, com reais e o resultado embaixo. */
export function InvestmentsHero({
  marketValue,
  marketValueUsd,
  invested,
}: {
  marketValue: string;
  marketValueUsd: string | null;
  invested: string;
}) {
  const result = subtract(marketValue, invested);
  return (
    <Hero
      label="Investimentos em cripto, a valor de mercado"
      value={<Amount value={marketValueUsd ?? marketValue} currency={marketValueUsd ? "USD" : "BRL"} />}
      below={
        <>
          {marketValueUsd && <Amount value={marketValue} className="text-muted" />}
          <Change amount={result} fraction={ratio(result, invested)} />
          <span className="text-muted">
            sobre o custo de <Amount value={invested} />
          </span>
        </>
      }
    />
  );
}
