// Os ícones do painel, desenhados aqui: traço simples, 20 px, na cor do texto.
import type { ReactNode, SVGProps } from "react";

function Icon({ children, ...props }: SVGProps<SVGSVGElement> & { children: ReactNode }) {
  return (
    <svg
      width="20"
      height="20"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      {...props}
    >
      {children}
    </svg>
  );
}

export const Trend = () => (
  <Icon>
    <path d="M3 17 9 11l4 4 8-8" />
    <path d="M15 7h6v6" />
  </Icon>
);

export const Overview = () => (
  <Icon>
    <path d="M4 19V5" />
    <path d="M4 19h16" />
    <path d="m7 14 4-4 3 3 5-6" />
  </Icon>
);

export const Spark = () => (
  <Icon>
    <path d="M12 3v18" />
    <path d="M3 12h18" />
    <path d="m5.6 5.6 12.8 12.8" />
    <path d="m18.4 5.6-12.8 12.8" />
  </Icon>
);

export const Paperclip = () => (
  <Icon>
    <path d="m20 11.5-7.8 7.8a5 5 0 0 1-7.1-7.1l8.5-8.5a3.3 3.3 0 0 1 4.7 4.7l-8.5 8.5a1.7 1.7 0 0 1-2.4-2.4l7.8-7.8" />
  </Icon>
);

export const Send = () => (
  <Icon>
    <path d="M12 19V5" />
    <path d="m5 12 7-7 7 7" />
  </Icon>
);

export const Target = () => (
  <Icon>
    <circle cx="12" cy="12" r="8.5" />
    <circle cx="12" cy="12" r="4.5" />
    <path d="M12 12 19 5" />
    <path d="M16 5h3v3" />
  </Icon>
);

export const Wallet = () => (
  <Icon>
    <rect x="3" y="6" width="18" height="13" rx="2.5" />
    <path d="M3 10h18" />
    <path d="M16 14.5h2" />
  </Icon>
);

export const Receipt = () => (
  <Icon>
    <path d="M6 3h12v18l-3-2-3 2-3-2-3 2z" />
    <path d="M9 8h6M9 12h6" />
  </Icon>
);

export const Swap = () => (
  <Icon>
    <path d="M7 4 4 7l3 3" />
    <path d="M4 7h13" />
    <path d="m17 14 3 3-3 3" />
    <path d="M20 17H7" />
  </Icon>
);

export const Eye = () => (
  <Icon>
    <path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12Z" />
    <circle cx="12" cy="12" r="2.8" />
  </Icon>
);

export const EyeOff = () => (
  <Icon>
    <path d="M10.6 5.6A9.6 9.6 0 0 1 12 5.5c6 0 9.5 6.5 9.5 6.5a16 16 0 0 1-2.9 3.7" />
    <path d="M6.1 7.4A16 16 0 0 0 2.5 12S6 18.5 12 18.5a9.4 9.4 0 0 0 4.4-1.1" />
    <path d="M9.9 9.9a2.8 2.8 0 0 0 4.2 4.2" />
    <path d="m3 3 18 18" />
  </Icon>
);

export const Sun = () => (
  <Icon>
    <circle cx="12" cy="12" r="4" />
    <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
  </Icon>
);

export const Moon = () => (
  <Icon>
    <path d="M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5Z" />
  </Icon>
);

export const Monitor = () => (
  <Icon>
    <rect x="3" y="4" width="18" height="12" rx="2" />
    <path d="M8 20h8M12 16v4" />
  </Icon>
);

export const Chevron = ({ open }: { open: boolean }) => (
  <Icon style={{ transform: open ? "rotate(180deg)" : undefined, transition: "transform 0.15s" }}>
    <path d="m6 9 6 6 6-6" />
  </Icon>
);

export const Check = () => (
  <Icon width="16" height="16" strokeWidth="2.2">
    <path d="m5 12.5 4.5 4.5L19 7.5" />
  </Icon>
);

/** A marca do painel: uma linha subindo, num círculo. */
export const Logo = () => (
  <span className="grid size-9 place-items-center rounded-full bg-ink text-bg" aria-hidden="true">
    <svg width="18" height="18" viewBox="0 0 18 18">
      <path d="M2 13 L7 8 L10 11 L16 4" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  </span>
);

const coins: Record<string, { mark: string; color: string }> = {
  BTC: { mark: "₿", color: "#f7931a" },
  ETH: { mark: "Ξ", color: "#627eea" },
};

/** O selo de um ativo na lista: a cor e o símbolo dele, ou a primeira letra. */
export function AssetMark({ symbol }: { symbol: string }) {
  const coin = coins[symbol] ?? { mark: symbol.slice(0, 1), color: "var(--muted)" };
  return (
    <span
      className="grid size-10 shrink-0 place-items-center rounded-full text-[18px] font-semibold text-white"
      style={{ background: coin.color }}
      aria-hidden="true"
    >
      {coin.mark}
    </span>
  );
}
