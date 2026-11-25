// As peças visuais do painel, no estilo do shadcn/ui: componentes pequenos,
// do próprio projeto, com as classes do Tailwind e as variantes em cva.
import { cva, type VariantProps } from "class-variance-authority";
import { clsx, type ClassValue } from "clsx";
import {
  type ComponentProps,
  type CSSProperties,
  type KeyboardEvent,
  type ReactNode,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { twMerge } from "tailwind-merge";

import { Check, Chevron } from "@/components/icons";
import { type Currency, isNegative, isZero, moneyParts, percent, signedMoney } from "@/lib/format";

export function cn(...classes: ClassValue[]): string {
  return twMerge(clsx(classes));
}

const button = cva(
  "inline-flex items-center justify-center gap-1.5 rounded-full border px-3.5 py-1.5 text-[13.5px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-45",
  {
    variants: {
      variant: {
        default: "border-line bg-surface hover:bg-surface-2",
        primary: "border-ink bg-ink text-bg hover:opacity-90",
        danger: "border-line bg-surface text-bad hover:border-bad",
        ghost: "border-transparent text-muted hover:bg-surface-2 hover:text-ink",
      },
    },
    defaultVariants: { variant: "default" },
  },
);

export function Button({
  className,
  variant,
  ...props
}: ComponentProps<"button"> & VariantProps<typeof button>) {
  return <button type="button" className={cn(button({ variant }), className)} {...props} />;
}

/** Um botão só de ícone, redondo, com o nome para quem usa leitor de tela. */
export function IconButton({ label, className, ...props }: ComponentProps<"button"> & { label: string }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      className={cn(
        "grid size-9 place-items-center rounded-full text-muted transition-colors hover:bg-surface-2 hover:text-ink",
        className,
      )}
      {...props}
    />
  );
}

/** O título de uma seção, fora dos cartões, como no painel de referência. */
export function SectionTitle({ children, action }: { children: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <h2 className="text-[15px] font-semibold">{children}</h2>
      {action}
    </div>
  );
}

export function Card({
  title,
  hint,
  children,
}: {
  title?: string;
  hint?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="flex min-w-0 flex-col gap-3.5 rounded-2xl bg-surface p-5 shadow-[0_1px_2px_rgba(0,0,0,0.04),0_0_0_1px_var(--line)]">
      {title && (
        <header className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1.5">
          <h2 className="text-[15px] font-semibold">{title}</h2>
          {hint && <p className="text-[13px] text-muted">{hint}</p>}
        </header>
      )}
      {children}
    </section>
  );
}

/**
 * Um valor em dinheiro, com os centavos mais apagados. Fica borrado quando os
 * valores estão escondidos.
 */
export function Amount({
  value,
  currency = "BRL",
  className,
}: {
  value: string;
  currency?: Currency;
  className?: string;
}) {
  const [whole, cents] = moneyParts(value, currency);
  return (
    <span className={cn("sensitive tabular-nums", className)}>
      {whole}
      <span className="text-muted">{cents}</span>
    </span>
  );
}

/**
 * Um valor de cripto: em dólar, em destaque, e em reais, menor, embaixo. Sem
 * a cotação do dólar, só em reais.
 */
export function DualAmount({
  usd,
  brl,
  align = "right",
  size = "md",
}: {
  usd: string | null | undefined;
  brl: string;
  align?: "left" | "right";
  size?: "md" | "lg";
}) {
  return (
    <span className={cn("flex flex-col leading-tight", align === "right" ? "items-end" : "items-start")}>
      {usd ? (
        <>
          <Amount value={usd} currency="USD" className={cn("font-semibold", size === "lg" && "text-[17px]")} />
          <Amount value={brl} className="text-[12.5px] text-muted" />
        </>
      ) : (
        <Amount value={brl} className={cn("font-semibold", size === "lg" && "text-[17px]")} />
      )}
    </span>
  );
}

/**
 * Quanto um valor mudou: "+R$ 16.376,07  +2,53%", em verde se subiu e em
 * vermelho se caiu. A fração é uma proporção (ponto flutuante serve).
 */
export function Change({
  amount,
  fraction,
  currency = "BRL",
  className,
}: {
  amount: string;
  fraction?: number | null;
  currency?: Currency;
  className?: string;
}) {
  const down = isNegative(amount);
  const flat = isZero(amount);
  const shown = signedMoney(amount, currency);
  return (
    <span
      className={cn(
        "inline-flex items-center gap-2 tabular-nums",
        down ? "text-bad" : flat ? "text-muted" : "text-accent",
        className,
      )}
    >
      <span className="sensitive">{shown}</span>
      {fraction !== undefined && fraction !== null && (
        <>
          <span className="h-3 w-px bg-line" aria-hidden="true" />
          <span>
            {fraction > 0 ? "+" : ""}
            {percent(fraction)}
          </span>
        </>
      )}
    </span>
  );
}

/** Um número de resumo pequeno, para fileiras de destaques. */
export function Tile({
  label,
  value,
  detail,
}: {
  label: string;
  value: ReactNode;
  detail?: ReactNode;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-2xl bg-surface px-5 py-4 shadow-[0_1px_2px_rgba(0,0,0,0.04),0_0_0_1px_var(--line)]">
      <span className="text-[13px] text-muted">{label}</span>
      <span className="font-display text-[22px] leading-tight font-semibold">{value}</span>
      {detail && <span className="text-[13px] text-muted">{detail}</span>}
    </div>
  );
}

const chip = cva(
  "inline-flex items-center rounded-full px-2 py-0.5 text-[12px] font-medium whitespace-nowrap tabular-nums",
  {
    variants: {
      tone: {
        good: "bg-accent-soft text-accent",
        bad: "bg-bad-soft text-bad",
        warn: "bg-warn-soft text-warn",
        wait: "bg-surface-2 text-muted",
      },
    },
    defaultVariants: { tone: "wait" },
  },
);

export function Chip({ tone, children }: VariantProps<typeof chip> & { children: ReactNode }) {
  return <span className={chip({ tone })}>{children}</span>;
}

// O campo de texto: sem o contorno grosso do foco, que vira uma borda verde e
// um halo suave, como o resto do painel.
const control =
  "w-full rounded-xl border border-line bg-surface px-3 py-2 text-[14px] text-ink outline-none transition-[border-color,box-shadow] placeholder:text-muted hover:border-muted/40 focus-visible:border-accent focus-visible:shadow-[0_0_0_3px_var(--accent-soft)]";

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <label className="flex min-w-0 flex-col gap-1 text-[13px] font-medium text-muted">
      {label}
      {children}
      {hint && <span className="text-[12.5px] font-normal">{hint}</span>}
    </label>
  );
}

export function Input({ className, ...props }: ComponentProps<"input">) {
  return <input className={cn(control, className)} {...props} />;
}

/**
 * Uma escolha entre várias opções, num menu que abre embaixo (ou em cima, sem
 * espaço) do botão. Substitui o select nativo, que abre com o visual do
 * sistema. É uma listbox: setas, Home e End movem, Enter e espaço escolhem,
 * Esc fecha; clicar fora também fecha. O menu vai para o fim da página (portal),
 * para nenhum contêiner com rolagem cortá-lo.
 */
export function Dropdown<T extends string>({
  label,
  options,
  value,
  onChange,
  size = "md",
  align = "start",
  className,
}: {
  /** O nome do controle, para quem usa leitor de tela. */
  label: string;
  options: readonly { value: T; label: ReactNode }[];
  value: T;
  onChange: (value: T) => void;
  size?: "sm" | "md";
  /** De que lado o menu se alinha com o botão. */
  align?: "start" | "end";
  className?: string;
}) {
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const [open, setOpen] = useState(false);
  const [active, setActiveState] = useState(0);
  // O item em destaque também num ref: duas teclas seguidas, antes de a tela
  // redesenhar, partem do valor certo.
  const activeRef = useRef(0);
  const setActive = (index: number) => {
    activeRef.current = index;
    setActiveState(index);
  };
  const [place, setPlace] = useState<CSSProperties>({ visibility: "hidden" });
  const selected = Math.max(
    0,
    options.findIndex((option) => option.value === value),
  );

  const show = (index = selected) => {
    setActive(index);
    setPlace({ visibility: "hidden" });
    setOpen(true);
  };
  const close = (focus = true) => {
    setOpen(false);
    if (focus) trigger.current?.focus();
  };
  const choose = (index: number) => {
    const option = options[index];
    if (option && option.value !== value) onChange(option.value);
    close();
  };

  // Posiciona o menu junto ao botão; sem espaço embaixo, abre em cima.
  useLayoutEffect(() => {
    if (!open || !trigger.current || !list.current) return;
    const button = trigger.current.getBoundingClientRect();
    const height = list.current.offsetHeight;
    const above = button.bottom + 6 + height > window.innerHeight - 8 && button.top - 6 - height > 8;
    setPlace({
      top: above ? button.top - 6 - height : button.bottom + 6,
      minWidth: button.width,
      ...(align === "end" ? { right: window.innerWidth - button.right } : { left: button.left }),
    });
  }, [open, align]);

  // O foco vai para a lista só depois de ela estar no lugar: um elemento
  // ainda invisível não recebe foco.
  const placed = place.top !== undefined;
  useEffect(() => {
    if (open && placed) list.current?.focus({ preventScroll: true });
  }, [open, placed]);

  // Fecha ao clicar fora, ao rolar a página (o menu ficaria solto) e ao mudar o tamanho da janela.
  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => {
      const target = event.target as Node;
      if (!trigger.current?.contains(target) && !list.current?.contains(target)) close(false);
    };
    const scrolled = (event: Event) => {
      if (!list.current?.contains(event.target as Node)) close(false);
    };
    const resized = () => close(false);
    document.addEventListener("pointerdown", outside);
    window.addEventListener("scroll", scrolled, true);
    window.addEventListener("resize", resized);
    return () => {
      document.removeEventListener("pointerdown", outside);
      window.removeEventListener("scroll", scrolled, true);
      window.removeEventListener("resize", resized);
    };
  }, [open]);

  useEffect(() => {
    if (open) document.getElementById(`${id}-${active}`)?.scrollIntoView({ block: "nearest" });
  }, [open, active, id]);

  const onListKey = (event: KeyboardEvent<HTMLElement>) => {
    const last = options.length - 1;
    const active = activeRef.current;
    const moves: Record<string, number> = {
      ArrowDown: Math.min(last, active + 1),
      ArrowUp: Math.max(0, active - 1),
      Home: 0,
      End: last,
    };
    if (event.key in moves) {
      event.preventDefault();
      setActive(moves[event.key]!);
    } else if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      choose(activeRef.current);
    } else if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      close();
    } else if (event.key === "Tab") {
      close(false);
    }
  };

  return (
    <>
      <button
        ref={trigger}
        type="button"
        aria-label={label}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? `${id}-list` : undefined}
        onClick={() => (open ? close() : show())}
        onKeyDown={(event) => {
          // Aberto, as teclas que chegam ao botão (antes de o foco ir para a lista) movem o destaque.
          if (open) {
            if (event.key !== "Enter" && event.key !== " ") onListKey(event);
          } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            show();
          }
        }}
        className={cn(
          "inline-flex items-center gap-1 rounded-full font-medium whitespace-nowrap text-ink shadow-[0_0_0_1px_var(--line)] transition-colors hover:bg-surface-2",
          size === "md" ? "py-1.5 pr-2.5 pl-3.5 text-[13.5px]" : "py-1 pr-2 pl-3 text-[12.5px]",
          open && "bg-surface-2",
          className,
        )}
      >
        {options[selected]?.label}
        <span className="text-muted [&_svg]:size-4">
          <Chevron open={open} />
        </span>
      </button>
      {open &&
        createPortal(
          <ul
            ref={list}
            id={`${id}-list`}
            role="listbox"
            aria-label={label}
            tabIndex={-1}
            aria-activedescendant={`${id}-${active}`}
            onKeyDown={onListKey}
            style={place}
            className="fixed z-50 max-h-72 overflow-y-auto rounded-xl bg-surface p-1 shadow-[0_10px_30px_rgba(0,0,0,0.14),0_0_0_1px_var(--line)] outline-none"
          >
            {options.map((option, index) => (
              <li
                key={option.value}
                id={`${id}-${index}`}
                role="option"
                aria-selected={index === selected}
                onPointerMove={() => setActive(index)}
                onClick={() => choose(index)}
                className={cn(
                  "flex cursor-pointer items-center justify-between gap-4 rounded-lg px-2.5 py-1.5 whitespace-nowrap text-ink select-none",
                  size === "md" ? "text-[13.5px]" : "text-[12.5px]",
                  index === active && "bg-surface-2",
                  index === selected && "font-medium",
                )}
              >
                {option.label}
                <span className={cn("text-accent", index !== selected && "invisible")}>
                  <Check />
                </span>
              </li>
            ))}
          </ul>,
          document.body,
        )}
    </>
  );
}

/** Um aviso dentro de um cartão: erro de uma consulta ou de um formulário. */
export function Notice({ tone = "bad", children }: { tone?: "bad" | "warn" | "good"; children: ReactNode }) {
  return (
    <p
      role={tone === "bad" ? "alert" : "status"}
      className={cn(
        "rounded-xl px-3.5 py-2.5 text-[13.5px]",
        tone === "bad" && "bg-bad-soft text-bad",
        tone === "warn" && "bg-warn-soft text-warn",
        tone === "good" && "bg-accent-soft text-accent",
      )}
    >
      {children}
    </p>
  );
}

/**
 * Os resumos vêm do Analytics, e ele pode estar fora do ar. O cadastro e as
 * ordens são do Core e continuam funcionando: a tela diz isso, em vez de só
 * mostrar um erro.
 */
export function SummariesDown() {
  return (
    <Notice tone="warn">
      Os resumos não estão respondendo agora. Contas, lançamentos e ordens continuam funcionando, e os resumos voltam
      sozinhos.
    </Notice>
  );
}

export function Empty({ children }: { children: ReactNode }) {
  return <p className="py-2 text-[13.5px] text-muted">{children}</p>;
}

/** Dois blocos lado a lado no painel inteiro, o primeiro mais largo; empilhados nas telas menores. */
export function Split({ children }: { children: ReactNode }) {
  return <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]">{children}</div>;
}

/** Uma linha de lista: título, detalhe embaixo e, à direita, o que vier em children. */
export function ListRow({
  title,
  detail,
  leading,
  children,
}: {
  title: ReactNode;
  detail?: ReactNode;
  leading?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <div className="flex items-center gap-3 border-t border-line py-3 first:border-t-0 first:pt-0 last:pb-0">
      {leading}
      <div className="min-w-0 flex-1">
        <div className="truncate font-medium">{title}</div>
        {detail && <div className="truncate text-[13px] text-muted">{detail}</div>}
      </div>
      {children}
    </div>
  );
}

/** Uma escolha entre poucas opções, em pílulas: as abas do painel, comprar ou vender. */
export function Toggle<T extends string>({
  label,
  options,
  value,
  onChange,
  stretch = true,
}: {
  label: string;
  options: Record<T, ReactNode>;
  value: T;
  onChange: (value: T) => void;
  stretch?: boolean;
}) {
  return (
    <div
      className={cn(
        "gap-1 rounded-full bg-surface-2 p-1",
        stretch ? "grid auto-cols-fr grid-flow-col" : "inline-flex w-fit",
      )}
      role="group"
      aria-label={label}
    >
      {(Object.keys(options) as T[]).map((option) => (
        <button
          key={option}
          type="button"
          aria-pressed={option === value}
          onClick={() => onChange(option)}
          className={cn(
            "inline-flex items-center justify-center gap-1.5 rounded-full px-3.5 py-1.5 text-[13.5px] font-medium whitespace-nowrap text-muted transition-colors hover:text-ink",
            option === value && "bg-surface text-ink shadow-[0_1px_2px_rgba(0,0,0,0.08)]",
          )}
        >
          {options[option]}
        </button>
      ))}
    </div>
  );
}

/** Uma barra horizontal de 0 a 1, para pesos e categorias. */
export function Bar({ fraction, tone = "accent" }: { fraction: number; tone?: "accent" | "series" | "muted" }) {
  const width = `${Math.max(0, Math.min(1, fraction)) * 100}%`;
  return (
    <span className="relative block h-2 rounded-full bg-surface-2">
      <i
        className={cn(
          "absolute inset-y-0 left-0 rounded-full",
          tone === "accent" && "bg-accent",
          tone === "series" && "bg-series-2",
          tone === "muted" && "bg-muted",
        )}
        style={{ width }}
      />
    </span>
  );
}

export function Table({ head, children }: { head: ReactNode; children: ReactNode }) {
  return (
    <div className="-mx-5 -mb-5 overflow-x-auto">
      <table className="w-full min-w-[640px] border-collapse text-[14px] [&_td]:border-t [&_td]:border-line [&_td]:px-3.5 [&_td]:py-3 [&_td:first-child]:pl-5 [&_td:last-child]:pr-5">
        <thead className="[&_th]:px-3.5 [&_th]:pb-2 [&_th]:text-left [&_th]:text-[12.5px] [&_th]:font-medium [&_th]:whitespace-nowrap [&_th]:text-muted [&_th:first-child]:pl-5 [&_th:last-child]:pr-5">
          {head}
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

/** Classes de uma célula numérica: à direita, sem quebra, algarismos alinhados. */
export const numeric = "text-right whitespace-nowrap tabular-nums";

/** Um controle deslizante, com o valor escolhido à direita do rótulo. */
export function Slider({
  label,
  value,
  min,
  max,
  step = 1,
  onChange,
  display,
  hint,
}: {
  label: string;
  value: number;
  min: number;
  max: number;
  step?: number;
  onChange: (value: number) => void;
  display: ReactNode;
  hint?: ReactNode;
}) {
  return (
    <label className="flex flex-col gap-1.5 text-[13px]">
      <span className="flex items-baseline justify-between gap-3">
        <span className="text-muted">{label}</span>
        <b className="tabular-nums">{display}</b>
      </span>
      <input
        type="range"
        min={min}
        max={max}
        step={step}
        value={value}
        onChange={(e) => onChange(Number(e.target.value))}
        className="range w-full cursor-pointer"
        // O trilho fica verde até o valor escolhido (desenho, não dinheiro).
        style={{ "--fill": `${max > min ? ((value - min) / (max - min)) * 100 : 0}%` } as CSSProperties}
      />
      {hint && <span className="text-[12px] text-muted">{hint}</span>}
    </label>
  );
}
