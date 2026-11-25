// Formatação dos valores que vêm da API.
//
// Dinheiro e quantidade chegam como texto decimal ("1234.50") e nunca viram
// número de ponto flutuante: a formatação mexe só no texto, e as contas de
// dinheiro são feitas em centavos inteiros (bigint). Ponto flutuante só entra
// em proporções (percentuais) e nas coordenadas dos gráficos, onde um erro na
// décima casa não muda nada na tela.

/** Separa um decimal em texto em sinal, parte inteira e parte fracionária. */
function parts(value: string): { negative: boolean; whole: string; fraction: string } {
  const negative = value.startsWith("-");
  const [whole = "0", fraction = ""] = (negative ? value.slice(1) : value).split(".");
  return { negative, whole, fraction };
}

/** "1234567" vira "1.234.567". */
function grouped(whole: string): string {
  return whole.replace(/\B(?=(\d{3})+(?!\d))/g, ".");
}

export type Currency = "BRL" | "USD";

const symbols: Record<Currency, string> = { BRL: "R$", USD: "US$" };

/**
 * Um valor em dinheiro separado em duas partes, para a tela poder mostrar os
 * centavos mais apagados: "1234.5" vira ["R$ 1.234", ",50"].
 */
export function moneyParts(value: string, currency: Currency = "BRL"): [string, string] {
  const { negative, whole, fraction } = parts(value);
  const cents = (fraction + "00").slice(0, 2);
  return [`${negative ? "−" : ""}${symbols[currency]} ${grouped(whole)}`, `,${cents}`];
}

/** Dinheiro em reais: "1234.5" vira "R$ 1.234,50"; "-12" vira "−R$ 12,00". */
export function money(value: string): string {
  return moneyParts(value).join("");
}

/** Dinheiro em dólar, no formato brasileiro: "1234.5" vira "US$ 1.234,50". */
export function usd(value: string): string {
  return moneyParts(value, "USD").join("");
}

/** Como money, com o sinal de mais nos positivos: para resultados. */
export function signedMoney(value: string, currency: Currency = "BRL"): string {
  const formatted = moneyParts(value, currency).join("");
  return value.startsWith("-") || isZero(value) ? formatted : `+${formatted}`;
}

/** Quantidade ou preço: "0.00016316" vira "0,00016316"; "612340.00" vira "612.340,00". */
export function decimal(value: string): string {
  const { negative, whole, fraction } = parts(value);
  return `${negative ? "−" : ""}${grouped(whole)}${fraction ? "," + fraction : ""}`;
}

export function isZero(value: string): boolean {
  return /^-?0*(\.0*)?$/.test(value);
}

export function isNegative(value: string): boolean {
  return value.startsWith("-") && !isZero(value);
}

/** Um valor em reais como centavos inteiros: "12.5" vira 1250n. */
export function toCents(value: string): bigint {
  const { negative, whole, fraction } = parts(value);
  const cents = BigInt(whole) * 100n + BigInt((fraction + "00").slice(0, 2));
  return negative ? -cents : cents;
}

/** Centavos inteiros de volta para o texto decimal: 1250n vira "12.50". */
export function fromCents(cents: bigint): string {
  const negative = cents < 0n;
  const abs = negative ? -cents : cents;
  return `${negative ? "-" : ""}${abs / 100n}.${(abs % 100n).toString().padStart(2, "0")}`;
}

/** Soma valores em reais, em centavos inteiros. */
export function sum(values: string[]): string {
  return fromCents(values.reduce((total, value) => total + toCents(value), 0n));
}

/** a - b, em centavos inteiros. */
export function subtract(a: string, b: string): string {
  return fromCents(toCents(a) - toCents(b));
}

/**
 * Que fração `part` é de `whole`, de 0 a 1. É uma proporção, para barras e
 * percentuais: aqui ponto flutuante serve.
 */
export function ratio(part: string, whole: string): number {
  const total = Number(whole);
  return total === 0 ? 0 : Number(part) / total;
}

/** 0.2093 vira "20,9%". */
export function percent(fraction: number): string {
  return `${(fraction * 100).toFixed(1).replace(".", ",").replace("-", "−")}%`;
}

/** "2026-11-16" vira "16/11/2026". */
export function date(day: string): string {
  const [year, month, dayOfMonth] = day.slice(0, 10).split("-");
  return `${dayOfMonth}/${month}/${year}`;
}

/** "2026-11-16" vira "16/11". */
export function shortDate(day: string): string {
  return date(day).slice(0, 5);
}

/** Uma hora cheia da API ("2026-11-16T14:00", já no fuso do usuário) vira "16/11 14h". */
export function shortHour(hour: string): string {
  return `${shortDate(hour)} ${hour.slice(11, 13)}h`;
}

const dateTime = new Intl.DateTimeFormat("pt-BR", {
  day: "2-digit",
  month: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
});

/** Um instante (ISO) na hora do computador do usuário: "16/11, 13:02:41". */
export function instant(iso: string): string {
  return dateTime.format(new Date(iso));
}

/** O dia de um instante (ISO) na hora do computador do usuário: "16/11". */
export function instantDay(iso: string): string {
  const when = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(when.getDate())}/${pad(when.getMonth() + 1)}`;
}

/** A data de hoje no computador do usuário, como "2026-11-16". */
export function today(): string {
  const now = new Date();
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
}

const monthNames = [
  "janeiro", "fevereiro", "março", "abril", "maio", "junho",
  "julho", "agosto", "setembro", "outubro", "novembro", "dezembro",
];

/** "2026-11" vira "novembro de 2026". */
export function monthName(month: string): string {
  const [year, index] = month.split("-");
  return `${monthNames[Number(index) - 1]} de ${year}`;
}

/**
 * O que o usuário digitou num campo de valor, como a API espera: "1.234,50"
 * vira "1234.50". Quem diz se o valor é válido é a API.
 */
export function typed(value: string): string {
  const text = value.trim().replace(/\s/g, "");
  return text.includes(",") ? text.replace(/\./g, "").replace(",", ".") : text;
}

/** O primeiro dia de um período do gráfico, contado a partir de hoje, ou undefined para todo o histórico. */
export function periodStart(period: "1M" | "3M" | "6M" | "YTD" | "1A" | "TUDO", now = new Date()): string | undefined {
  const pad = (n: number) => String(n).padStart(2, "0");
  const iso = (d: Date) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
  switch (period) {
    case "TUDO":
      return undefined;
    case "YTD":
      return `${now.getFullYear()}-01-01`;
    default: {
      const months = { "1M": 1, "3M": 3, "6M": 6, "1A": 12 }[period];
      // O mesmo dia, N meses antes; num mês mais curto, o último dia dele (31/03 menos 1 mês é 28/02).
      const target = new Date(now.getFullYear(), now.getMonth() - months, 1);
      const lastDay = new Date(target.getFullYear(), target.getMonth() + 1, 0).getDate();
      target.setDate(Math.min(now.getDate(), lastDay));
      return iso(target);
    }
  }
}

/** Para ordenar do maior para o menor valor em dinheiro, comparando em centavos inteiros. */
export function byValue<T>(value: (item: T) => string) {
  return (a: T, b: T): number => {
    const diff = toCents(value(b)) - toCents(value(a));
    return diff > 0n ? 1 : diff < 0n ? -1 : 0;
  };
}

/** A hora de um instante (ISO) no computador do usuário: "13:02". */
export function clock(iso: string): string {
  const when = new Date(iso);
  return `${String(when.getHours()).padStart(2, "0")}:${String(when.getMinutes()).padStart(2, "0")}`;
}

/** Só a primeira letra maiúscula: "novembro de 2026" vira "Novembro de 2026". */
export function capitalized(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}
