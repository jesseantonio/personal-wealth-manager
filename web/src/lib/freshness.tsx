// O aviso de "atualizando" (ADR-012).
//
// Uma mudança é gravada no Core na hora, e chega aos resumos do Analytics por
// evento, um instante depois. Toda resposta do Core que muda um saldo traz a
// accountVersion em que a conta ficou, e os resumos mostram a versão que já
// aplicaram. Enquanto a versão dos resumos for menor, a tela avisa que está
// atualizando, em vez de mostrar o número antigo como se fosse o atual.
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";

import { type Account, api } from "./api";
import { accountSummariesKey, fetchAccountSummaries } from "./queries";

/** A versão que os resumos precisam alcançar, por conta. */
type Pending = Record<string, number>;

interface Freshness {
  /** Há mudança gravada no Core que os resumos ainda não mostram. */
  updating: boolean;
  /** A espera passou do normal: o Analytics pode estar fora. A tela continua esperando. */
  late: boolean;
  /** Avisa que a conta mudou no Core e ficou nesta versão. */
  expect: (accountId: string, version: number) => void;
  /** Como expect, lendo no Core a versão atual da conta (depois de uma ordem). */
  expectAccount: (accountId: string) => Promise<void>;
}

const FreshnessContext = createContext<Freshness | null>(null);

/** Quanto esperar pelos resumos antes de avisar que eles estão atrasados. */
const lateAfter = 10_000;

/** Quanto depois de as contas chegarem os outros resumos são relidos de novo. */
const settleDelay = 1_500;

export function FreshnessProvider({ children }: { children: ReactNode }) {
  const client = useQueryClient();
  const [pending, setPending] = useState<Pending>({});
  const [late, setLate] = useState(false);
  const updating = Object.keys(pending).length > 0;

  // Enquanto há o que esperar, os resumos das contas são relidos bem depressa.
  const summaries = useQuery({
    queryKey: accountSummariesKey,
    queryFn: fetchAccountSummaries,
    // Atrasados, a espera continua, mais devagar: quando o Analytics voltar,
    // os resumos alcançam o Core e o aviso some sozinho.
    refetchInterval: updating ? (late ? 2_000 : 400) : false,
  });

  useEffect(() => {
    if (!updating || !summaries.data) return;
    const applied = new Map(summaries.data.accounts.map((a) => [a.accountId, a.accountVersion]));
    const still = Object.entries(pending).filter(([id, version]) => (applied.get(id) ?? 0) < version);
    if (still.length === Object.keys(pending).length) return;
    setPending(Object.fromEntries(still));
    if (still.length === 0) {
      // Os resumos das contas alcançaram o Core: todos são relidos com o valor
      // novo. E mais uma vez logo depois: os gastos por categoria vêm de outro
      // evento, aplicado por outro consumidor, que pode chegar um instante depois.
      setLate(false);
      const refresh = () => void client.invalidateQueries({ queryKey: ["analytics"] });
      refresh();
      setTimeout(refresh, settleDelay);
    }
  }, [updating, pending, summaries.data, client]);

  useEffect(() => {
    if (!updating) return;
    const timer = setTimeout(() => setLate(true), lateAfter);
    return () => clearTimeout(timer);
  }, [updating]);

  const expect = useCallback(
    (accountId: string, version: number) => {
      setPending((now) => ({ ...now, [accountId]: Math.max(now[accountId] ?? 0, version) }));
      // O saldo e o extrato são do Core e já mudaram: são relidos na hora.
      void client.invalidateQueries({ queryKey: ["core", "accounts"] });
      void client.invalidateQueries({ queryKey: ["core", "transactions"] });
    },
    [client],
  );

  const expectAccount = useCallback(
    async (accountId: string) => {
      const account = await api.get<Account>(`/api/accounts/${accountId}`);
      expect(accountId, account.accountVersion);
    },
    [expect],
  );

  const value = useMemo(
    () => ({ updating, late, expect, expectAccount }),
    [updating, late, expect, expectAccount],
  );
  return <FreshnessContext.Provider value={value}>{children}</FreshnessContext.Provider>;
}

export function useFreshness(): Freshness {
  const value = useContext(FreshnessContext);
  if (!value) throw new Error("useFreshness precisa do FreshnessProvider");
  return value;
}
