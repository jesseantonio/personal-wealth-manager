// O chat do Claude ao lado de qualquer tela, e os botões que o abrem com uma
// frase pronta (ADR-033).
import { type ReactNode, useEffect } from "react";
import { Link, useLocation } from "react-router";

import { ClaudePanel } from "@/components/ClaudeChat";
import * as Icons from "@/components/icons";
import { cn, IconButton } from "@/components/ui";
import { useClaude } from "@/lib/claude";

/**
 * Um pedido pronto ao Claude: abre o chat com a frase escrita. É o lugar dos
 * formulários de antes ("cadastrar financiamento", "comprar BTC").
 */
export function AskClaude({
  prompt,
  children,
  className,
}: {
  prompt: string;
  children: ReactNode;
  className?: string;
}) {
  const { ask } = useClaude();
  return (
    <button
      type="button"
      onClick={() => ask(prompt)}
      className={cn(
        "inline-flex items-center gap-1.5 rounded-full bg-accent-soft px-3 py-1.5 text-[13px] font-medium text-accent transition-colors hover:bg-accent hover:text-bg",
        className,
      )}
    >
      <Icons.Spark />
      {children}
    </button>
  );
}

/** Uma fileira de pedidos prontos. */
export function AskRow({ children }: { children: ReactNode }) {
  return <div className="flex flex-wrap gap-2">{children}</div>;
}

/** O botão flutuante e a gaveta com o chat. Fora da tela Claude, que já é o chat. */
export function ClaudeDrawer() {
  const { open, ask, close } = useClaude();
  const { pathname } = useLocation();

  useEffect(() => {
    if (!open) return;
    const onKey = (event: KeyboardEvent) => event.key === "Escape" && close();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, close]);

  if (pathname === "/claude") return null;
  return (
    <>
      {!open && (
        <button
          type="button"
          onClick={() => ask()}
          aria-label="Pedir ao Claude"
          className="fixed right-4 bottom-24 z-20 inline-flex items-center gap-2 rounded-full bg-accent p-3 text-[14px] font-semibold text-bg shadow-[0_8px_24px_rgba(0,0,0,0.25)] transition-transform hover:scale-105 md:right-8 md:bottom-8 md:px-4"
        >
          <Icons.Spark /> <span className="hidden md:inline">Pedir ao Claude</span>
        </button>
      )}
      {open && (
        <div className="fixed inset-0 z-30 flex justify-end bg-black/30 backdrop-blur-[2px]" onClick={close}>
          <aside
            role="dialog"
            aria-label="Chat com o Claude"
            onClick={(event) => event.stopPropagation()}
            className="flex h-full w-full max-w-[460px] flex-col gap-3 bg-bg p-4 shadow-[-8px_0_32px_rgba(0,0,0,0.25)] md:p-5"
          >
            <header className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-2 text-[16px] font-semibold">
                <Icons.Spark /> Claude
              </span>
              <span className="flex items-center gap-1">
                <Link to="/claude" onClick={close} className="text-[13px] text-muted hover:text-ink">
                  tela cheia
                </Link>
                <IconButton label="Fechar o chat" onClick={close}>
                  ×
                </IconButton>
              </span>
            </header>
            <div className="min-h-0 flex-1">
              <ClaudePanel variant="drawer" />
            </div>
          </aside>
        </div>
      )}
    </>
  );
}
