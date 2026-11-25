// O Claude em qualquer tela (ADR-033): as telas não têm formulários; um botão
// "pedir ao Claude" abre o chat ao lado, com a frase já escrita, e a pessoa só
// confere, completa (um anexo, um valor) e manda.
import { createContext, type ReactNode, useCallback, useContext, useMemo, useState } from "react";

/** Uma frase para o chat, com um número que muda a cada pedido (o mesmo texto duas vezes conta). */
export interface Draft {
  text: string;
  id: number;
}

interface ClaudeUi {
  open: boolean;
  draft: Draft | null;
  /** Abre o chat ao lado; com prompt, deixa a frase escrita na caixa de mensagem. */
  ask: (prompt?: string) => void;
  close: () => void;
  /** O chat pega a frase, uma vez. */
  clearDraft: () => void;
}

const ClaudeContext = createContext<ClaudeUi | null>(null);

export function ClaudeProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<Draft | null>(null);
  const ask = useCallback((prompt?: string) => {
    if (prompt) setDraft({ text: prompt, id: Date.now() });
    setOpen(true);
  }, []);
  const close = useCallback(() => setOpen(false), []);
  const clearDraft = useCallback(() => setDraft(null), []);
  const value = useMemo(() => ({ open, draft, ask, close, clearDraft }), [open, draft, ask, close, clearDraft]);
  return <ClaudeContext.Provider value={value}>{children}</ClaudeContext.Provider>;
}

export function useClaude(): ClaudeUi {
  const value = useContext(ClaudeContext);
  if (!value) throw new Error("useClaude precisa do ClaudeProvider");
  return value;
}
