import { type ReactNode, useEffect, useRef, useState } from "react";
import { NavLink, Route, Routes, useLocation } from "react-router";

import { ClaudeDrawer } from "./components/ClaudeDrawer";
import * as Icons from "./components/icons";
import { ProfileSwitcher } from "./components/ProfileSwitcher";
import { cn, IconButton } from "./components/ui";
import { activeStatuses } from "./lib/api";
import { clock, decimal, instant } from "./lib/format";
import { useFreshness } from "./lib/freshness";
import { isRealQuote, quoteSource } from "./lib/labels";
import { usePrivacy } from "./lib/privacy";
import { useAssistantStatus, useOrders, usePendingSignals, useUsdRate } from "./lib/queries";
import { Claude } from "./pages/Claude";
import { Orders } from "./pages/Orders";
import { Overview } from "./pages/Overview";
import { Planning } from "./pages/Planning";
import { Portfolio } from "./pages/Portfolio";
import { Spending } from "./pages/Spending";
import { Strategy } from "./pages/Strategy";

const views: { path: string; title: string; icon: () => ReactNode }[] = [
  { path: "/", title: "Visão geral", icon: Icons.Overview },
  { path: "/carteira", title: "Carteira", icon: Icons.Wallet },
  { path: "/gastos", title: "Gastos", icon: Icons.Receipt },
  { path: "/planejamento", title: "Planejamento", icon: Icons.Target },
  { path: "/ordens", title: "Ordens", icon: Icons.Swap },
  { path: "/estrategia", title: "Estratégia", icon: Icons.Trend },
  { path: "/claude", title: "Claude", icon: Icons.Spark },
];

const themes = ["sistema", "claro", "escuro"] as const;
type Theme = (typeof themes)[number];
const themeIcons: Record<Theme, () => ReactNode> = { sistema: Icons.Monitor, claro: Icons.Sun, escuro: Icons.Moon };

function useTheme(): [Theme, () => void] {
  const [theme, setTheme] = useState<Theme>(() => {
    try {
      const saved = localStorage.getItem("carteira-theme");
      return themes.find((t) => t === saved) ?? "sistema";
    } catch {
      return "sistema";
    }
  });
  useEffect(() => {
    const root = document.documentElement;
    if (theme === "sistema") root.removeAttribute("data-theme");
    else root.setAttribute("data-theme", theme === "claro" ? "light" : "dark");
    try {
      localStorage.setItem("carteira-theme", theme);
    } catch {
      // Sem armazenamento (janela anônima): o tema vale só para esta visita.
    }
  }, [theme]);
  return [theme, () => setTheme(themes[(themes.indexOf(theme) + 1) % themes.length]!)];
}

/**
 * Acompanha as ordens em qualquer tela: devolve quantas estão em andamento,
 * para o selo do menu, e percebe quando uma delas termina.
 *
 * O desfecho de uma ordem muda o saldo da conta no Core (a reserva vira
 * compra, ou volta). Os resumos precisam alcançar essa mudança, e a ordem pode
 * terminar com o usuário em outra tela: por isso isto fica aqui, e não na tela
 * de Ordens.
 */
function useOrderSettlements(): number {
  const { expectAccount } = useFreshness();
  const orders = useOrders(50);
  const seen = useRef<Map<string, string> | null>(null);

  useEffect(() => {
    if (!orders.data) return;
    const before = seen.current;
    seen.current = new Map(orders.data.map((order) => [order.orderId, order.status]));
    if (!before) return; // a primeira leitura só registra o que já existia
    for (const order of orders.data) {
      const changed = before.get(order.orderId) !== order.status;
      // Uma ordem recusada não reservou nada: o saldo não mudou.
      if (changed && !activeStatuses.has(order.status) && order.status !== "rejected") {
        void expectAccount(order.accountId);
      }
    }
  }, [orders.data, expectAccount]);

  return orders.data?.filter((order) => activeStatuses.has(order.status)).length ?? 0;
}

/** A cotação do dólar no topo de toda tela: "US$ 1 = R$ 5,4213", com a hora. */
function DollarRate() {
  const usd = useUsdRate();
  if (!usd) return null;
  return (
    <span
      className="inline-flex items-center gap-2 rounded-full bg-surface px-3 py-1.5 text-[13px] shadow-[0_0_0_1px_var(--line)]"
      title={`Cotação de ${instant(usd.quotedAt)} · ${quoteSource(usd.source)}`}
    >
      {!isRealQuote(usd.source) && <span className="size-1.5 rounded-full bg-warn" aria-label="simulada" />}
      <span className="text-muted">US$ 1 =</span>
      <b className="font-semibold tabular-nums">R$ {decimal(usd.price)}</b>
      <span className="hidden text-[12px] text-muted sm:inline">{clock(usd.quotedAt)}</span>
    </span>
  );
}

/**
 * O ícone do Claude, com um anel: verde quando a assinatura está conectada,
 * apagado quando não está.
 */
function ClaudeRing() {
  const status = useAssistantStatus();
  const connected = status.data?.connected === true;
  return (
    <span
      className={cn(
        "grid size-8 place-items-center rounded-full ring-2 transition-colors",
        connected ? "ring-accent" : "ring-line",
      )}
      title={connected ? "Claude conectado" : "Claude não conectado"}
    >
      <Icons.Spark />
    </span>
  );
}

function NavItem({ path, title, icon: Icon, badge }: (typeof views)[number] & { badge?: number }) {
  return (
    <NavLink
      to={path}
      end
      aria-label={badge ? `${title}, ${badge} ${path === "/estrategia" ? "esperando aprovação" : "em andamento"}` : title}
      title={title}
      className={({ isActive }) =>
        cn(
          "relative grid size-11 place-items-center rounded-xl text-muted transition-colors hover:bg-surface-2 hover:text-ink",
          isActive && "bg-surface-2 text-ink",
        )
      }
    >
      {path === "/claude" ? <ClaudeRing /> : <Icon />}
      {badge ? (
        <span className="absolute top-1 right-1 grid size-4 place-items-center rounded-full bg-warn text-[10px] font-semibold text-bg">
          {badge}
        </span>
      ) : null}
    </NavLink>
  );
}

export function App() {
  const { pathname } = useLocation();
  const [theme, nextTheme] = useTheme();
  const [hidden, togglePrivacy] = usePrivacy();
  const { updating, late } = useFreshness();
  const pendingOrders = useOrderSettlements();
  // As compras dos planos DCA esperando aprovação: o selo da Estratégia.
  const pendingApprovals = usePendingSignals().data?.length ?? 0;
  const badges: Record<string, number> = { "/ordens": pendingOrders, "/estrategia": pendingApprovals };
  const title = views.find((view) => view.path === pathname)?.title ?? "Carteira";
  const ThemeIcon = themeIcons[theme];

  const privacy = (
    <IconButton label={hidden ? "Mostrar os valores" : "Esconder os valores"} onClick={togglePrivacy}>
      {hidden ? <Icons.EyeOff /> : <Icons.Eye />}
    </IconButton>
  );
  const themeButton = (
    <IconButton label={`Tema: ${theme}`} onClick={nextTheme}>
      <ThemeIcon />
    </IconButton>
  );

  return (
    <div className="min-h-dvh md:pl-[76px]">
      {/* Barra lateral só de ícones, no painel inteiro. */}
      <aside className="fixed inset-y-0 left-0 z-20 hidden w-[76px] flex-col items-center justify-between border-r border-line bg-bg py-5 md:flex">
        <div className="flex flex-col items-center gap-6">
          <Icons.Logo />
          <nav aria-label="Telas" className="flex flex-col gap-1.5">
            {views.map((view) => (
              <NavItem key={view.path} {...view} badge={badges[view.path]} />
            ))}
          </nav>
        </div>
        <div className="flex flex-col items-center gap-1">
          {privacy}
          {themeButton}
          <ProfileSwitcher placement="side" />
        </div>
      </aside>

      <main className="mx-auto flex max-w-[1180px] min-w-0 flex-col gap-7 px-4 pt-4 pb-28 md:px-8 md:pt-7 md:pb-12">
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
          <div className="flex items-center gap-3">
            <span className="md:hidden">
              <Icons.Logo />
            </span>
            <h1 className="text-[22px] font-semibold">{title}</h1>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {updating && (
              <span
                role="status"
                className={cn(
                  "rounded-full px-3 py-1.5 text-[12.5px]",
                  late ? "bg-bad-soft text-bad" : "bg-warn-soft text-warn",
                )}
              >
                {late ? "resumos atrasados: o que você lançou está salvo" : "atualizando os resumos…"}
              </span>
            )}
            <DollarRate />
            <span className="flex items-center md:hidden">
              {privacy}
              {themeButton}
              <ProfileSwitcher placement="top" />
            </span>
          </div>
        </div>

        <Routes>
          <Route path="/" element={<Overview />} />
          <Route path="/carteira" element={<Portfolio />} />
          <Route path="/gastos" element={<Spending />} />
          <Route path="/ordens" element={<Orders />} />
          <Route path="/planejamento" element={<Planning />} />
          <Route path="/estrategia" element={<Strategy />} />
          <Route path="/claude" element={<Claude />} />
          <Route path="*" element={<Overview />} />
        </Routes>

        <footer className="pt-2 text-[12.5px] text-muted">
          Tudo roda neste computador, sem login e sem portas abertas para fora. As cotações são reais (BTC e ETH da
          Binance, dólar comercial da AwesomeAPI), consultadas sem enviar nenhum dado seu; sem internet, valem a última
          cotação ou um preço simulado. As ordens são executadas numa corretora simulada: nenhum dinheiro real é
          movimentado.
        </footer>
      </main>

      <ClaudeDrawer />

      {/* No celular, a navegação fica embaixo, numa pílula flutuante. */}
      <nav
        aria-label="Telas"
        className="fixed inset-x-4 bottom-4 z-10 flex justify-around rounded-2xl bg-surface/95 p-1.5 shadow-[0_4px_24px_rgba(0,0,0,0.12),0_0_0_1px_var(--line)] backdrop-blur md:hidden"
      >
        {views.map((view) => (
          <NavItem key={view.path} {...view} badge={badges[view.path]} />
        ))}
      </nav>
    </div>
  );
}
