"""Gera os documentos de exemplo de uma usuária média (fictícia).

    python exemplos/usuario-medio/gerar.py

Cria, nesta pasta: o holerite, o extrato do FGTS, o demonstrativo do
financiamento habitacional (PDFs), o extrato da conta corrente e a fatura do
cartão (OFX). Todos são FICTÍCIOS e dizem isso no próprio documento: servem
para testar o chat com o Claude e para carregar o sistema (carregar.sh).

Os PDFs são escritos aqui mesmo, sem biblioteca: texto em Helvetica, linhas e
caixas. Os OFX vêm em windows-1252, como os bancos brasileiros exportam.
"""

from decimal import Decimal as D
from pathlib import Path

HERE = Path(__file__).resolve().parent
BS = chr(92)  # barra invertida, escrita assim para não depender de escape

# ---------- PDF mínimo ----------


def _pdf_text(text: str) -> str:
    return text.replace(BS, BS + BS).replace("(", BS + "(").replace(")", BS + ")")


class Page:
    """Uma página A4 (595 x 842 pontos), desenhada de cima para baixo."""

    def __init__(self) -> None:
        self.ops: list[str] = []

    def text(self, x: float, y: float, text: str, size: float = 10, bold: bool = False, gray: float = 0) -> None:
        font = "F2" if bold else "F1"
        self.ops.append(f"{gray} g BT /{font} {size} Tf {x} {842 - y} Td ({_pdf_text(text)}) Tj ET")

    def right(self, x: float, y: float, text: str, size: float = 10, bold: bool = False) -> None:
        # Largura aproximada da Helvetica: 0,52 do tamanho por caractere.
        self.text(x - len(text) * size * 0.52, y, text, size, bold)

    def line(self, x1: float, y1: float, x2: float, y2: float, width: float = 0.6) -> None:
        self.ops.append(f"0 G {width} w {x1} {842 - y1} m {x2} {842 - y2} l S")

    def box(self, x: float, y: float, w: float, h: float, fill: float | None = None) -> None:
        if fill is not None:
            self.ops.append(f"{fill} g {x} {842 - y - h} {w} {h} re f")
        self.ops.append(f"0 G 0.6 w {x} {842 - y - h} {w} {h} re S")

    def stamp(self) -> None:
        """A faixa que diz que o documento é fictício, no topo e no rodapé."""
        self.box(40, 18, 515, 20, fill=0.92)
        self.text(52, 32, "EXEMPLO FICTICIO PARA TESTE - NAO E UM DOCUMENTO REAL", 9, bold=True, gray=0.35)
        self.text(40, 822, "Gerado por exemplos/usuario-medio/gerar.py (personal-wealth-manager). Dados inventados.", 7, gray=0.45)


def write_pdf(path: Path, page: Page) -> None:
    content = "\n".join(page.ops).encode("cp1252")
    objects = [
        b"<< /Type /Catalog /Pages 2 0 R >>",
        b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
        b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R /F2 5 0 R >> >> /Contents 6 0 R >>",
        b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
        b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>",
        b"<< /Length " + str(len(content)).encode() + b" >>\nstream\n" + content + b"\nendstream",
    ]
    out = bytearray(b"%PDF-1.4\n")
    offsets = []
    for i, obj in enumerate(objects, start=1):
        offsets.append(len(out))
        out += f"{i} 0 obj\n".encode() + obj + b"\nendobj\n"
    xref = len(out)
    out += f"xref\n0 {len(objects) + 1}\n0000000000 65535 f \n".encode()
    for offset in offsets:
        out += f"{offset:010d} 00000 n \n".encode()
    out += f"trailer\n<< /Size {len(objects) + 1} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n".encode()
    path.write_bytes(bytes(out))


def brl(value: D) -> str:
    """1234.5 vira 1.234,50."""
    whole, cents = f"{value:.2f}".split(".")
    sign = "-" if whole.startswith("-") else ""
    whole = whole.lstrip("-")
    groups = []
    while whole:
        groups.insert(0, whole[-3:])
        whole = whole[:-3]
    return sign + ".".join(groups) + "," + cents


# ---------- A usuária ----------

NOME = "Ana Paula Exemplo"
EMPRESA = "Empresa Exemplo Comercio Ltda"
CNPJ = "00.000.000/0001-00"

BRUTO = D("5200.00")
INSS = D("548.76")
IRRF = D("0.00")
VALE = D("312.00")
SAUDE = D("89.90")
LIQUIDO = BRUTO - INSS - IRRF - VALE - SAUDE  # 4.249,34
FGTS_MES = (BRUTO * D("0.08")).quantize(D("0.01"))  # 416,00

FGTS_SALDO = D("23418.57")

FINANCIADO = D("180000.00")
SALDO_DEVEDOR = D("158311.74")
PARCELAS_RESTANTES = 312
TAXA_EFETIVA = "9,85"
ENCARGOS = D("61.47")


def holerite() -> None:
    p = Page()
    p.stamp()
    p.text(40, 62, "DEMONSTRATIVO DE PAGAMENTO DE SALARIO", 14, bold=True)
    p.text(40, 80, "Competencia: novembro/2026  -  Pagamento: 05/12/2026", 10)
    p.box(40, 92, 515, 58)
    p.text(50, 108, f"Empregador: {EMPRESA}   CNPJ: {CNPJ}", 9)
    p.text(50, 124, f"Funcionaria: {NOME}   Cargo: Analista Administrativa", 9)
    p.text(50, 140, "Admissao: 03/03/2021   Matricula: 000123   Regime: CLT", 9)

    y = 172
    p.box(40, y - 14, 515, 20, fill=0.9)
    for x, title in [(48, "Cod."), (90, "Descricao"), (300, "Referencia")]:
        p.text(x, y, title, 9, bold=True)
    p.right(460, y, "Vencimentos", 9, bold=True)
    p.right(548, y, "Descontos", 9, bold=True)
    rows = [
        ("001", "Salario base", "30 dias", BRUTO, None),
        ("901", "INSS (tabela progressiva)", "", None, INSS),
        ("902", "IRRF", "isento", None, IRRF),
        ("910", "Vale-transporte", "6%", None, VALE),
        ("920", "Plano de saude (coparticipacao)", "", None, SAUDE),
    ]
    for code, desc, ref, earn, deduct in rows:
        y += 20
        p.text(48, y, code, 9)
        p.text(90, y, desc, 9)
        p.text(300, y, ref, 9)
        if earn is not None:
            p.right(460, y, brl(earn), 9)
        if deduct is not None:
            p.right(548, y, brl(deduct), 9)
    y += 16
    p.line(40, y, 555, y)
    y += 18
    descontos = INSS + IRRF + VALE + SAUDE
    p.text(48, y, "Totais", 10, bold=True)
    p.right(460, y, brl(BRUTO), 10, bold=True)
    p.right(548, y, brl(descontos), 10, bold=True)
    y += 30
    p.box(330, y - 16, 225, 28, fill=0.92)
    p.text(340, y + 2, "Valor liquido", 11, bold=True)
    p.right(548, y + 2, "R$ " + brl(LIQUIDO), 12, bold=True)

    y += 50
    p.box(40, y - 14, 515, 40)
    bases = [
        ("Salario base", BRUTO),
        ("Base INSS", BRUTO),
        ("Base FGTS", BRUTO),
        ("FGTS do mes (8%)", FGTS_MES),
        ("Base IRRF", BRUTO - INSS),
    ]
    for i, (label, value) in enumerate(bases):
        x = 50 + i * 101
        p.text(x, y, label, 8, gray=0.35)
        p.text(x, y + 16, brl(value), 10, bold=True)
    p.text(40, y + 60, "Credito em conta: Conta corrente  -  Banco Exemplo  -  ag. 0001  c/c 00000-0", 8, gray=0.35)
    write_pdf(HERE / "holerite-2026-11.pdf", p)


def extrato_fgts() -> None:
    p = Page()
    p.stamp()
    p.text(40, 62, "EXTRATO DA CONTA VINCULADA DO FGTS", 14, bold=True)
    p.text(40, 80, "Periodo: 01/08/2026 a 10/11/2026", 10)
    p.box(40, 92, 515, 42)
    p.text(50, 108, f"Trabalhadora: {NOME}   Empregador: {EMPRESA}", 9)
    p.text(50, 124, "Data de admissao: 03/03/2021   Categoria: empregado CLT   Situacao: ativa", 9)

    y = 160
    p.box(40, y - 14, 515, 20, fill=0.9)
    p.text(48, y, "Data", 9, bold=True)
    p.text(120, y, "Lancamento", 9, bold=True)
    p.right(460, y, "Valor", 9, bold=True)
    p.right(548, y, "Saldo", 9, bold=True)
    saldo = FGTS_SALDO - 3 * FGTS_MES - D("124.93") - D("128.07") - D("131.18")
    movimentos = [
        ("07/08/2026", "115 DEPOSITO JULHO/2026", FGTS_MES),
        ("10/08/2026", "CREDITO DE JAM 0,002466", D("124.93")),
        ("05/09/2026", "115 DEPOSITO AGOSTO/2026", FGTS_MES),
        ("10/09/2026", "CREDITO DE JAM 0,002466", D("128.07")),
        ("07/10/2026", "115 DEPOSITO SETEMBRO/2026", FGTS_MES),
        ("10/10/2026", "CREDITO DE JAM 0,002466", D("131.18")),
    ]
    p.text(48, y + 20, "01/08/2026", 9)
    p.text(120, y + 20, "SALDO ANTERIOR", 9)
    p.right(548, y + 20, brl(saldo), 9)
    y += 20
    for data, desc, valor in movimentos:
        y += 20
        saldo += valor
        p.text(48, y, data, 9)
        p.text(120, y, desc, 9)
        p.right(460, y, brl(valor), 9)
        p.right(548, y, brl(saldo), 9)
    assert saldo == FGTS_SALDO, saldo
    y += 18
    p.line(40, y, 555, y)
    y += 30
    p.box(300, y - 16, 255, 28, fill=0.92)
    p.text(310, y + 2, "Saldo em 10/11/2026", 11, bold=True)
    p.right(548, y + 2, "R$ " + brl(FGTS_SALDO), 12, bold=True)
    p.text(40, y + 40, "O FGTS rende 3% ao ano mais a TR (JAM), creditados todo dia 10.", 8, gray=0.35)
    write_pdf(HERE / "extrato-fgts-2026-11.pdf", p)


def demonstrativo() -> None:
    p = Page()
    p.stamp()
    p.text(40, 62, "DEMONSTRATIVO DE FINANCIAMENTO HABITACIONAL", 14, bold=True)
    p.text(40, 80, "Posicao em 16/11/2026", 10)
    p.box(40, 92, 515, 58)
    p.text(50, 108, "Instituicao: Caixa Economica Federal (dados ficticios)   Contrato: 8.0000.0000000-0", 9)
    p.text(50, 124, f"Mutuaria: {NOME}   Imovel: apartamento residencial (exemplo)", 9)
    p.text(50, 140, "Modalidade: SBPE   Sistema de amortizacao: SAC   Indexador: TR", 9)

    juros = (SALDO_DEVEDOR * D("0.007858")).quantize(D("0.01"))
    amortizacao = (SALDO_DEVEDOR / PARCELAS_RESTANTES).quantize(D("0.01"))
    rows = [
        ("Valor financiado", "R$ " + brl(FINANCIADO)),
        ("Prazo total", "360 meses"),
        ("Parcelas pagas", "48"),
        ("Parcelas restantes", str(PARCELAS_RESTANTES)),
        ("Taxa de juros nominal", "9,42% ao ano"),
        ("Taxa de juros efetiva", f"{TAXA_EFETIVA}% ao ano"),
        ("Saldo devedor em 16/11/2026", "R$ " + brl(SALDO_DEVEDOR)),
        ("Proximo vencimento", "15/12/2026"),
    ]
    y = 172
    for label, value in rows:
        p.text(50, y, label, 10)
        p.right(548, y, value, 10, bold=True)
        y += 20
        p.line(50, y - 12, 548, y - 12, 0.3)

    y += 16
    p.text(40, y, "Composicao da proxima prestacao (15/12/2026)", 11, bold=True)
    y += 22
    parts = [
        ("Amortizacao", amortizacao),
        ("Juros", juros),
        ("Seguro MIP", D("38.22")),
        ("Seguro DFI", D("11.25")),
        ("Taxa de administracao", D("12.00")),
    ]
    for label, value in parts:
        p.text(50, y, label, 10)
        p.right(548, y, brl(value), 10)
        y += 18
    total = sum((v for _, v in parts), D(0))
    assert sum((v for _, v in parts[2:]), D(0)) == ENCARGOS
    p.line(50, y - 8, 548, y - 8)
    y += 8
    p.box(300, y - 16, 255, 28, fill=0.92)
    p.text(310, y + 2, "Prestacao", 11, bold=True)
    p.right(548, y + 2, "R$ " + brl(total), 12, bold=True)
    p.text(40, y + 40, "O saldo devedor e corrigido pela TR. Amortizacoes extras podem usar o FGTS, nas regras do SFH.", 8, gray=0.35)
    write_pdf(HERE / "demonstrativo-financiamento-2026-11.pdf", p)


# ---------- OFX ----------

ABERTURA_CONTA = D("2850.00")  # saldo da conta em 31/08/2026

PRESTACOES = {"09": "-1825.40", "10": "-1821.30", "11": "-1817.20"}
GASTOS = [
    # (dia, memo, valores de setembro, outubro, novembro; None = ainda não aconteceu)
    ("05", "CREDITO SALARIO EMPRESA EXEMPLO", [str(LIQUIDO)] * 3),
    ("08", "SUPERMERCADO ANGELONI", ["-612.35", "-587.10", "-643.80"]),
    ("10", "CELESC ENERGIA ELETRICA", ["-186.42", "-171.90", "-198.33"]),
    ("10", "VIVO INTERNET FIBRA", ["-119.90", "-119.90", "-119.90"]),
    ("12", "POSTO IPIRANGA COMBUSTIVEL", ["-230.00", "-250.00", "-215.40"]),
    ("15", "PRESTACAO HABITACIONAL CAIXA", list(PRESTACOES.values())),
    ("18", "DROGARIA PANVEL", ["-74.80", "-126.35", None]),
    ("20", "IFOOD", ["-96.70", "-132.40", None]),
    ("25", "SUPERMERCADO GIASSI", ["-298.40", "-315.20", None]),
]


def ofx(path: Path, kind: str, entries: list[tuple[str, str, str, str]], balance: D | None) -> None:
    """entries: (fitid, data AAAAMMDD, valor, memo)."""
    if kind == "bank":
        open_tag, close_tag = "<BANKMSGSRSV1><STMTTRNRS><STMTRS>", "</STMTRS></STMTTRNRS></BANKMSGSRSV1>"
    else:
        open_tag, close_tag = "<CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS>", "</CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1>"
    lines = [
        "OFXHEADER:100",
        "DATA:OFXSGML",
        "VERSION:102",
        "ENCODING:USASCII",
        "CHARSET:1252",
        "",
        "<OFX>",
        open_tag,
        "<CURDEF>BRL",
        "<BANKTRANLIST>",
    ]
    for fitid, day, amount, memo in entries:
        lines += [
            "<STMTTRN>",
            "<TRNTYPE>" + ("CREDIT" if not amount.startswith("-") else "DEBIT"),
            f"<DTPOSTED>{day}120000[-3:BRT]",
            f"<TRNAMT>{amount}",
            f"<FITID>{fitid}",
            f"<MEMO>{memo}",
            "</STMTTRN>",
        ]
    lines.append("</BANKTRANLIST>")
    if balance is not None:
        lines.append(f"<LEDGERBAL><BALAMT>{balance:.2f}<DTASOF>20261116</LEDGERBAL>")
    lines += [close_tag, "</OFX>", ""]
    path.write_bytes("\r\n".join(lines).encode("cp1252"))


def extrato_conta() -> D:
    entries = []
    saldo = ABERTURA_CONTA
    for i, month in enumerate(["09", "10", "11"]):
        for day, memo, values in GASTOS:
            amount = values[i]
            if amount is None:
                continue
            entries.append((f"2026{month}{day}{len(entries):03d}", f"2026{month}{day}", amount, memo))
    for _, _, amount, _ in sorted(entries, key=lambda e: e[1]):
        saldo += D(amount)
        assert saldo >= 0, "o extrato não pode deixar a conta negativa"
    ofx(HERE / "extrato-conta-2026-09-a-11.ofx", "bank", entries, saldo)
    return saldo


FATURA = [
    ("20261102", "-44.90", "NETFLIX.COM"),
    ("20261103", "-21.90", "SPOTIFY BRASIL"),
    ("20261104", "-32.50", "UBER TRIP"),
    ("20261106", "-159.90", "AMAZON MARKETPLACE"),
    ("20261108", "-86.00", "RESTAURANTE SABOR CASEIRO"),
    ("20261111", "-27.80", "UBER TRIP"),
    ("20261113", "-219.99", "MERCADO LIVRE"),
]


def fatura_cartao() -> None:
    entries = [(f"CC{day}{i:02d}", day, amount, memo) for i, (day, amount, memo) in enumerate(FATURA)]
    ofx(HERE / "fatura-cartao-2026-11.ofx", "card", entries, None)


if __name__ == "__main__":
    holerite()
    extrato_fgts()
    demonstrativo()
    final = extrato_conta()
    fatura_cartao()
    print(f"documentos gerados em {HERE}")
    print(f"líquido R$ {brl(LIQUIDO)} · FGTS do mês R$ {brl(FGTS_MES)} · saldo da conta no fim do extrato R$ {brl(final)}")
