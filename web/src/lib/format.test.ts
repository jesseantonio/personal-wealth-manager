import { describe, expect, it } from "vitest";

import {
  date,
  decimal,
  fromCents,
  isNegative,
  isZero,
  money,
  monthName,
  percent,
  ratio,
  shortDate,
  shortHour,
  signedMoney,
  subtract,
  sum,
  toCents,
  typed,
  usd,
  moneyParts,
  periodStart,
} from "./format";

describe("money", () => {
  it("formata em reais, com milhares e duas casas", () => {
    expect(money("1234.5")).toBe("R$ 1.234,50");
    expect(money("100")).toBe("R$ 100,00");
    expect(money("0.07")).toBe("R$ 0,07");
    expect(money("103855.44")).toBe("R$ 103.855,44");
  });

  it("mostra a dívida com o sinal antes do símbolo", () => {
    expect(money("-450.00")).toBe("−R$ 450,00");
  });

  it("não perde centavos em valores que o ponto flutuante não representa", () => {
    // Em ponto flutuante, 0.1 + 0.2 dá 0.30000000000000004.
    expect(sum(["0.10", "0.20"])).toBe("0.30");
    expect(money("999999999999999.99")).toBe("R$ 999.999.999.999.999,99");
  });

  it("põe o sinal de mais só nos resultados positivos", () => {
    expect(signedMoney("9.90")).toBe("+R$ 9,90");
    expect(signedMoney("-2.40")).toBe("−R$ 2,40");
    expect(signedMoney("0.00")).toBe("R$ 0,00");
  });
});

describe("decimal", () => {
  it("troca o ponto pela vírgula e agrupa os milhares", () => {
    expect(decimal("0.00016316")).toBe("0,00016316");
    expect(decimal("612340.00")).toBe("612.340,00");
    expect(decimal("100100")).toBe("100.100");
  });
});

describe("contas em centavos", () => {
  it("vai e volta sem perder nada", () => {
    for (const value of ["0.00", "12.50", "-12.50", "1000.07", "-0.01"]) {
      expect(fromCents(toCents(value))).toBe(value);
    }
    expect(toCents("12.5")).toBe(1250n);
    expect(toCents("7")).toBe(700n);
  });

  it("subtrai, inclusive para baixo de zero", () => {
    expect(subtract("5000.00", "1714.90")).toBe("3285.10");
    expect(subtract("100.00", "350.00")).toBe("-250.00");
  });

  it("reconhece zero e negativo", () => {
    expect(isZero("0.00")).toBe(true);
    expect(isZero("-0.00")).toBe(true);
    expect(isZero("0.01")).toBe(false);
    expect(isNegative("-0.01")).toBe(true);
    expect(isNegative("-0.00")).toBe(false);
  });
});

describe("proporções e datas", () => {
  it("calcula a fração e a mostra em porcento", () => {
    expect(ratio("25.00", "100.00")).toBe(0.25);
    expect(ratio("10.00", "0.00")).toBe(0);
    expect(percent(0.2093)).toBe("20,9%");
    expect(percent(-0.0271)).toBe("−2,7%");
  });

  it("formata datas e meses", () => {
    expect(date("2026-11-16")).toBe("16/11/2026");
    expect(shortDate("2026-11-16")).toBe("16/11");
    expect(shortHour("2026-11-16T09:00")).toBe("16/11 09h");
    expect(monthName("2026-11")).toBe("novembro de 2026");
  });
});

describe("typed", () => {
  it("aceita vírgula decimal e ponto de milhar, como se escreve no Brasil", () => {
    expect(typed("1.234,50")).toBe("1234.50");
    expect(typed(" 59,9 ")).toBe("59.9");
    expect(typed("0,001")).toBe("0.001");
  });

  it("não mexe no que já veio com ponto decimal", () => {
    expect(typed("100.00")).toBe("100.00");
    expect(typed("0.00016316")).toBe("0.00016316");
  });
});

describe("dólar", () => {
  it("formata em dólar no padrão brasileiro", () => {
    expect(usd("1234.5")).toBe("US$ 1.234,50");
    expect(usd("-20")).toBe("−US$ 20,00");
  });

  it("separa os centavos, para a tela mostrá-los mais apagados", () => {
    expect(moneyParts("103811.71")).toEqual(["R$ 103.811", ",71"]);
    expect(moneyParts("680.1", "USD")).toEqual(["US$ 680", ",10"]);
  });
});

describe("periodStart", () => {
  const now = new Date(2026, 10, 16); // 16/11/2026, na hora local

  it("conta os meses para trás a partir de hoje", () => {
    expect(periodStart("1M", now)).toBe("2026-10-16");
    expect(periodStart("3M", now)).toBe("2026-08-16");
    expect(periodStart("1A", now)).toBe("2025-11-16");
  });

  it("num mês mais curto, fica no último dia dele", () => {
    expect(periodStart("1M", new Date(2026, 2, 31))).toBe("2026-02-28");
    expect(periodStart("1A", new Date(2028, 1, 29))).toBe("2027-02-28");
    expect(periodStart("3M", new Date(2026, 4, 31))).toBe("2026-02-28");
  });

  it("começa o ano em 1º de janeiro, e todo o histórico não tem começo", () => {
    expect(periodStart("YTD", now)).toBe("2026-01-01");
    expect(periodStart("TUDO", now)).toBeUndefined();
  });

  it("põe o sinal do dólar nos resultados", () => {
    expect(signedMoney("12.5", "USD")).toBe("+US$ 12,50");
    expect(signedMoney("-3", "USD")).toBe("−US$ 3,00");
  });
});
