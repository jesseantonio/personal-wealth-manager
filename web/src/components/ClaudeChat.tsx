// O chat com o Claude (ADR-032 e ADR-033): a pessoa conecta a própria assinatura, conversa,
// manda documentos (holerite, extrato do FGTS, demonstrativo do financiamento,
// OFX) e o Claude propõe os lançamentos. Nada é gravado sem o "Confirmar".
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, type KeyboardEvent, useEffect, useRef, useState } from "react";

import * as Icons from "@/components/icons";
import { Amount, Button, Card, Chip, cn, Dropdown, Field, IconButton, Input, Notice } from "@/components/ui";
import {
  api,
  ApiError,
  type AssistantStatus,
  type ChatMessage,
  type Conversation,
  type MessageRequest,
  type Proposal,
} from "@/lib/api";
import { useClaude } from "@/lib/claude";
import { clock, date, decimal } from "@/lib/format";
import { readStatement } from "@/lib/ofx";
import { currentProfile } from "@/lib/profile";
import { accountTypes } from "@/lib/labels";
import { assistantStatusKey, conversationKey, useAccounts, useAssistantStatus, useConversation, useLoans } from "@/lib/queries";

// Uma conversa por perfil: a conversa é do perfil em que foi aberta (ADR-036).
const conversationStorage = `carteira-claude-conversa:${currentProfile() ?? "principal"}`;
const legacyConversationStorage = "carteira-claude-conversa";
const preferencesStorage = "carteira-claude-preferencias";

function remembered(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function remember(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // Sem armazenamento (janela anônima): vale só para esta visita.
  }
}

// ---------- Conectar ----------

function Connect({ compact }: { compact: boolean }) {
  const client = useQueryClient();
  const [token, setToken] = useState("");
  const connect = useMutation({
    mutationFn: () => api.put<AssistantStatus>("/api/assistant/connection", { token }),
    onSuccess: (status) => {
      setToken("");
      client.setQueryData(assistantStatusKey, status);
    },
  });

  function submit(event: FormEvent) {
    event.preventDefault();
    connect.mutate();
  }

  return (
    <div className={cn("flex w-full flex-col gap-4", !compact && "mx-auto max-w-[640px]")}>
      <Card title="Conectar a sua assinatura do Claude">
        <p className="text-[14px] text-muted">
          O chat roda o Claude Code aqui no seu computador, com a sua assinatura (Pro, Max ou superior), como o Claude
          Code no terminal. Não precisa de chave de API.
        </p>
        <ol className="flex list-decimal flex-col gap-2 pl-5 text-[14px]">
          <li>
            Num terminal com o Claude Code instalado e conectado à sua conta, rode{" "}
            <code className="rounded bg-surface-2 px-1.5 py-0.5">claude setup-token</code>.
          </li>
          <li>Ele abre o navegador para você autorizar e mostra um token, que vale um ano.</li>
          <li>Cole o token aqui. Ele é testado e guardado no cofre de segredos do sistema, e nunca aparece de novo.</li>
        </ol>
        <form onSubmit={submit} className="flex flex-col gap-3">
          <Field label="Token do claude setup-token">
            <Input
              required
              type="password"
              autoComplete="off"
              spellCheck={false}
              value={token}
              onChange={(e) => setToken(e.target.value)}
            />
          </Field>
          <Button type="submit" variant="primary" disabled={connect.isPending || token.trim() === ""}>
            {connect.isPending ? "Testando o token…" : "Conectar"}
          </Button>
          {connect.isError && <Notice>{connect.error.message}</Notice>}
        </form>
      </Card>
      <p className="px-1 text-[12.5px] text-muted">
        O sistema continua só no seu computador. O que você manda no chat, e o que o Claude lê da carteira para
        responder, vai para a Anthropic, como em qualquer conversa com o Claude, e conta no limite de uso da sua
        assinatura.
      </p>
    </div>
  );
}

// ---------- Propostas ----------

/** Os campos de uma proposta como a tela fala. */
const fieldLabels: Record<string, string> = {
  name: "Nome",
  gross: "Bruto por mês",
  net: "Líquido por mês",
  payDay: "Dia do pagamento",
  fgts: "Carteira assinada",
  vacationMonth: "Mês das férias",
  accountId: "Conta",
  salaryId: "Salário",
  loanId: "Financiamento",
  lender: "Banco",
  system: "Sistema",
  annualRate: "Taxa efetiva ao ano",
  monthlyFees: "Seguros e taxas por mês",
  originalAmount: "Valor financiado",
  outstanding: "Saldo devedor",
  remainingMonths: "Parcelas que faltam",
  nextDueDate: "Próximo vencimento",
  asOf: "Data",
  balance: "Saldo",
  kind: "Tipo",
  amount: "Valor",
  category: "Categoria",
  description: "Descrição",
  occurredOn: "Data",
  content: "Extrato",
  type: "Tipo de conta",
  institution: "Instituição",
  openingBalance: "Saldo inicial",
  creditLimit: "Limite do cartão",
  fromAccountId: "De",
  toAccountId: "Para",
  billingDay: "Dia da cobrança",
  subscriptionId: "Assinatura",
  symbol: "Ativo",
  side: "Operação",
  quantity: "Quantidade",
};

const moneyFields = new Set([
  "gross", "net", "monthlyFees", "originalAmount", "outstanding", "balance", "amount", "openingBalance", "creditLimit",
]);
const accountFields = new Set(["accountId", "fromAccountId", "toAccountId"]);
const dateFields = new Set(["nextDueDate", "asOf", "occurredOn"]);

const statuses: Record<Proposal["status"], { label: string; tone: "good" | "bad" | "warn" | "wait" }> = {
  pending: { label: "esperando você", tone: "warn" },
  confirmed: { label: "gravada", tone: "good" },
  rejected: { label: "recusada", tone: "wait" },
  failed: { label: "o Core recusou", tone: "bad" },
};

function FieldValue({ field, value }: { field: string; value: unknown }) {
  const accounts = useAccounts();
  const loans = useLoans();
  const text = String(value);
  if (moneyFields.has(field)) return <Amount value={text} />;
  if (dateFields.has(field)) return <>{date(text)}</>;
  if (field === "annualRate") return <>{decimal(text)}% ao ano</>;
  if (field === "fgts") return <>{value ? "sim" : "não"}</>;
  if (field === "system") return <>{text === "sac" ? "SAC" : "Price"}</>;
  if (field === "kind") return <>{text === "income" ? "receita" : "gasto"}</>;
  if (field === "content") return <>{text.split("\n").length} linhas</>;
  if (field === "type") return <>{accountTypes[text] ?? text}</>;
  if (field === "side") return <>{text === "buy" ? "compra" : "venda"}</>;
  if (field === "quantity") return <>{decimal(text)}</>;
  if (accountFields.has(field)) {
    const account = accounts.data?.find((a) => a.accountId === text);
    return <>{account ? `${account.name} (${accountTypes[account.type] ?? account.type})` : text}</>;
  }
  if (field === "loanId") return <>{loans.data?.find((l) => l.loanId === text)?.name ?? text}</>;
  return <>{text}</>;
}

function ProposalCard({ conversationId, proposal }: { conversationId: string; proposal: Proposal }) {
  const client = useQueryClient();
  const decide = useMutation({
    mutationFn: (decision: "confirm" | "reject") =>
      api.post<Conversation>(
        `/api/assistant/conversations/${conversationId}/proposals/${proposal.id}/${decision}`,
        {},
      ),
    onSuccess: (conversation, decision) => {
      client.setQueryData(conversationKey(conversationId), conversation);
      if (decision === "confirm") {
        // A gravação mudou o cadastro no Core e, pelos eventos, os resumos: tudo é relido.
        void client.invalidateQueries({ queryKey: ["core"] });
        for (const delay of [600, 2_000, 5_000]) {
          setTimeout(() => void client.invalidateQueries({ queryKey: ["analytics"] }), delay);
        }
      }
    },
  });
  const status = statuses[proposal.status];
  const fields = Object.entries(proposal.input ?? {}).filter(([, v]) => v !== null && v !== "" && v !== undefined);

  return (
    <div
      className={cn(
        "flex flex-col gap-3 rounded-2xl border p-4",
        proposal.status === "pending" ? "border-warn bg-warn-soft/40" : "border-line bg-surface",
      )}
    >
      <div className="flex items-center justify-between gap-3">
        <span className="font-medium">Proposta: {proposal.title}</span>
        <Chip tone={status.tone}>{status.label}</Chip>
      </div>
      <dl className="grid grid-cols-[minmax(0,auto)_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13.5px]">
        {fields.map(([field, value]) => (
          <div key={field} className="contents">
            <dt className="text-muted">{fieldLabels[field] ?? field}</dt>
            <dd className="min-w-0 truncate">
              <FieldValue field={field} value={value} />
            </dd>
          </div>
        ))}
      </dl>
      {proposal.status === "failed" && proposal.error && <Notice>{proposal.error}</Notice>}
      {proposal.status === "pending" && (
        <div className="flex gap-2">
          <Button variant="primary" disabled={decide.isPending} onClick={() => decide.mutate("confirm")}>
            Confirmar e gravar
          </Button>
          <Button disabled={decide.isPending} onClick={() => decide.mutate("reject")}>
            Recusar
          </Button>
        </div>
      )}
      {decide.isError && <Notice>{decide.error.message}</Notice>}
    </div>
  );
}

// ---------- Conversa ----------

function Bubble({ message }: { message: ChatMessage }) {
  const mine = message.role === "user";
  return (
    <div className={cn("flex flex-col gap-1.5", mine ? "items-end" : "items-start")}>
      {message.tools && message.tools.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {[...new Set(message.tools.map((t) => t.title))].map((title) => (
            <Chip key={title}>{title}</Chip>
          ))}
        </div>
      )}
      <div
        className={cn(
          "max-w-[min(640px,92%)] rounded-2xl px-4 py-2.5 text-[14.5px] leading-relaxed whitespace-pre-wrap",
          mine && "bg-accent text-bg",
          message.role === "assistant" && "bg-surface shadow-[0_0_0_1px_var(--line)]",
          message.role === "error" && "bg-bad-soft text-bad",
        )}
      >
        {message.text || (message.attachments?.length ? "" : "—")}
        {message.attachments && message.attachments.length > 0 && (
          <div className="mt-1.5 flex flex-wrap gap-1.5">
            {message.attachments.map((a) => (
              <span key={a.name} className="inline-flex items-center gap-1 rounded-full bg-bg/20 px-2 py-0.5 text-[12px]">
                <Icons.Paperclip /> {a.name}
              </span>
            ))}
          </div>
        )}
      </div>
      <span className="text-[11.5px] text-muted">{clock(message.at)}</span>
    </div>
  );
}

type AttachmentType = NonNullable<MessageRequest["attachments"]>[number]["mediaType"];

/**
 * O tipo de um arquivo, pela extensão (o OFX quase nunca vem com tipo do
 * navegador). Um tipo fora da lista vai como veio, e o assistente o recusa.
 */
function mediaType(file: File): AttachmentType {
  const extension = file.name.toLowerCase().split(".").pop() ?? "";
  const byExtension: Record<string, AttachmentType> = {
    pdf: "application/pdf",
    png: "image/png",
    jpg: "image/jpeg",
    jpeg: "image/jpeg",
    webp: "image/webp",
    gif: "image/gif",
    ofx: "application/x-ofx",
    csv: "text/csv",
    txt: "text/plain",
  };
  return byExtension[extension] ?? (file.type as AttachmentType);
}

function toBase64(bytes: Uint8Array): string {
  let binary = "";
  for (let i = 0; i < bytes.length; i += 0x8000) binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(binary);
}

/** O conteúdo do anexo em base64. O OFX vai convertido para UTF-8, com os acentos certos. */
async function encode(file: File): Promise<string> {
  if (mediaType(file) === "application/x-ofx") {
    return toBase64(new TextEncoder().encode(await readStatement(file)));
  }
  return toBase64(new Uint8Array(await file.arrayBuffer()));
}

interface Preferences {
  model: MessageRequest["model"];
  effort: MessageRequest["effort"];
}

function usePreferences(): [Preferences, (p: Preferences) => void] {
  const [prefs, setPrefs] = useState<Preferences>(() => {
    try {
      const saved = JSON.parse(remembered(preferencesStorage) ?? "{}") as Partial<Preferences>;
      return { model: saved.model ?? "opus", effort: saved.effort ?? "medium" };
    } catch {
      return { model: "opus", effort: "medium" };
    }
  });
  return [
    prefs,
    (next) => {
      setPrefs(next);
      remember(preferencesStorage, JSON.stringify(next));
    },
  ];
}

function Chat({ status, variant }: { status: AssistantStatus; variant: Variant }) {
  const { draft, clearDraft } = useClaude();
  const textarea = useRef<HTMLTextAreaElement>(null);
  const client = useQueryClient();
  const [conversationId, setConversationId] = useState<string | null>(
    // A conversa de antes dos perfis era do Principal, e continua nele.
    () => remembered(conversationStorage) ?? (currentProfile() ? null : remembered(legacyConversationStorage)),
  );
  const conversation = useConversation(conversationId);
  const [prefs, setPrefs] = usePreferences();
  const [text, setText] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const fileInput = useRef<HTMLInputElement>(null);
  const bottom = useRef<HTMLDivElement>(null);

  const start = useMutation({
    mutationFn: () => api.post<Conversation>("/api/assistant/conversations", {}),
    onSuccess: (created) => {
      client.setQueryData(conversationKey(created.conversationId), created);
      remember(conversationStorage, created.conversationId);
      setConversationId(created.conversationId);
    },
  });

  // Sem conversa, ou com uma que não existe mais (apagada pelo limite): começa outra.
  const missing = conversation.error instanceof ApiError && conversation.error.status === 404;
  useEffect(() => {
    if ((conversationId === null || missing) && !start.isPending && !start.isError) start.mutate();
  }, [conversationId, missing, start]);

  const send = useMutation({
    mutationFn: async (request: { id: string; text: string; files: File[] }) => {
      const attachments = await Promise.all(
        request.files.map(async (file) => ({ name: file.name, mediaType: mediaType(file), data: await encode(file) })),
      );
      return api.post<Conversation>(`/api/assistant/conversations/${request.id}/messages`, {
        text: request.text,
        model: prefs.model,
        effort: prefs.effort,
        attachments,
      } satisfies MessageRequest);
    },
    onMutate: () => {
      setText("");
      setFiles([]);
    },
    onSettled: (_data, _error, request) => {
      void client.invalidateQueries({ queryKey: conversationKey(request.id) });
    },
  });

  const disconnect = useMutation({
    mutationFn: () => api.delete("/api/assistant/connection"),
    onSuccess: () => void client.invalidateQueries({ queryKey: assistantStatusKey }),
  });

  // Uma frase pedida por outra tela ("pedir ao Claude") vai para a caixa de
  // mensagem, para a pessoa conferir, completar e mandar.
  useEffect(() => {
    if (!draft) return;
    setText(draft.text);
    clearDraft();
    textarea.current?.focus();
  }, [draft, clearDraft]);

  const data = conversation.data;
  const items = [
    ...(data?.messages ?? []).map((m) => ({ at: m.at, key: m.id, node: <Bubble key={m.id} message={m} /> })),
    ...(data?.proposals ?? []).map((p) => ({
      at: p.createdAt,
      key: p.id,
      node: <ProposalCard key={p.id} conversationId={data!.conversationId} proposal={p} />,
    })),
  ].sort((a, b) => a.at.localeCompare(b.at));
  const pending = data?.proposals.filter((p) => p.status === "pending").length ?? 0;
  const working = send.isPending || data?.busy;

  // Num bloco, sem devolver nada: o scrollIntoView devolve uma Promise nos
  // navegadores novos, e o React a trataria como a limpeza do efeito.
  useEffect(() => {
    void bottom.current?.scrollIntoView({ block: "end" });
  }, [items.length, working]);

  function submit(event?: FormEvent) {
    event?.preventDefault();
    if (!conversationId || working || (text.trim() === "" && files.length === 0)) return;
    send.mutate({ id: conversationId, text: text.trim(), files });
  }

  function onKey(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      submit();
    }
  }

  return (
    <div className={cn("flex flex-col gap-4", variant === "page" ? "min-h-[calc(100dvh-220px)]" : "h-full min-h-0")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-2 text-[13px] text-muted">
          <span className="size-2 rounded-full bg-accent" /> assinatura conectada
          {pending > 0 && <Chip tone="warn">{pending} proposta(s) esperando você</Chip>}
        </span>
        <div className="flex flex-wrap gap-2">
          <Button
            onClick={() => {
              remember(conversationStorage, null);
              remember(legacyConversationStorage, null);
              setConversationId(null);
            }}
            disabled={Boolean(working)}
          >
            Nova conversa
          </Button>
          <Button onClick={() => disconnect.mutate()} disabled={disconnect.isPending}>
            Desconectar
          </Button>
        </div>
      </div>

      <div className={cn("flex flex-1 flex-col gap-4", variant === "drawer" && "min-h-0 overflow-y-auto pr-1")}>
        {data && items.length === 0 && (
          <Card>
            <p className="text-[14px]">
              Mande o seu <b>holerite</b>, o <b>extrato do FGTS</b> ou o <b>demonstrativo do financiamento</b> (PDF ou foto),
              ou um extrato <b>OFX</b>. O Claude lê, tira os números e propõe os lançamentos; você confere e confirma cada um.
            </p>
            <p className="text-[13px] text-muted">
              Também dá para perguntar: “quanto economizo amortizando R$ 20 mil?”, “como fica meu patrimônio em 10 anos?”
            </p>
          </Card>
        )}
        {items.map((item) => item.node)}
        {working && (
          <div className="flex items-center gap-2 text-[13.5px] text-muted" role="status">
            <span className="size-2 animate-pulse rounded-full bg-accent" /> O Claude está trabalhando… (com documentos,
            pode levar alguns minutos)
          </div>
        )}
        {send.isError && <Notice>{send.error.message}</Notice>}
        {conversation.isError && !missing && <Notice>{conversation.error.message}</Notice>}
        <div ref={bottom} />
      </div>

      <form
        onSubmit={submit}
        className={cn(
          "flex flex-col gap-2 rounded-2xl bg-surface p-2.5 shadow-[0_4px_24px_rgba(0,0,0,0.12),0_0_0_1px_var(--line)]",
          variant === "page" && "sticky bottom-24 md:bottom-4",
        )}
      >
        {files.length > 0 && (
          <div className="flex flex-wrap gap-1.5 px-1">
            {files.map((file) => (
              <span key={file.name} className="inline-flex items-center gap-1.5 rounded-full bg-surface-2 px-2.5 py-1 text-[12.5px]">
                <Icons.Paperclip /> {file.name}
                <button
                  type="button"
                  aria-label={`Tirar ${file.name}`}
                  className="text-muted hover:text-ink"
                  onClick={() => setFiles(files.filter((f) => f !== file))}
                >
                  ×
                </button>
              </span>
            ))}
          </div>
        )}
        <div className="flex items-end gap-2">
          <IconButton label="Anexar arquivos" type="button" onClick={() => fileInput.current?.click()}>
            <Icons.Paperclip />
          </IconButton>
          <input
            ref={fileInput}
            type="file"
            multiple
            hidden
            accept=".pdf,.png,.jpg,.jpeg,.webp,.gif,.ofx,.csv,.txt"
            onChange={(e) => {
              setFiles([...files, ...Array.from(e.target.files ?? [])].slice(0, 10));
              e.target.value = "";
            }}
          />
          <textarea
            ref={textarea}
            rows={variant === "drawer" ? 2 : 1}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={onKey}
            placeholder="Mensagem para o Claude"
            aria-label="Mensagem para o Claude"
            className="max-h-40 min-h-10 flex-1 resize-none bg-transparent px-1 py-2 text-[14.5px] outline-none placeholder:text-muted"
          />
          <IconButton label="Enviar" type="submit" disabled={Boolean(working)}>
            <Icons.Send />
          </IconButton>
        </div>
        <div className="flex flex-wrap items-center gap-2 px-1 text-[12.5px] text-muted">
          <Dropdown
            label="Modelo"
            size="sm"
            options={status.models.map((m) => ({ value: m.id as Preferences["model"], label: m.label }))}
            value={prefs.model}
            onChange={(model) => setPrefs({ ...prefs, model })}
          />
          <Dropdown
            label="Esforço"
            size="sm"
            options={status.efforts.map((e) => ({
              value: e.id as Preferences["effort"],
              label: `Esforço: ${e.label.toLowerCase()}`,
            }))}
            value={prefs.effort}
            onChange={(effort) => setPrefs({ ...prefs, effort })}
          />
          <span>Enter envia · Shift+Enter quebra a linha · nada é gravado sem você confirmar</span>
        </div>
      </form>
    </div>
  );
}

type Variant = "page" | "drawer";

/** O chat inteiro: a conexão da assinatura, ou a conversa. Na tela Claude e no chat ao lado. */
export function ClaudePanel({ variant }: { variant: Variant }) {
  const status = useAssistantStatus();
  if (status.isPending) return <p className="text-muted">Conferindo a conexão…</p>;
  if (status.isError) {
    return (
      <Notice tone="warn">
        O chat com o Claude não está respondendo agora ({status.error.message}). O resto do painel segue funcionando.
      </Notice>
    );
  }
  return status.data.connected ? <Chat status={status.data} variant={variant} /> : <Connect compact={variant === "drawer"} />;
}
