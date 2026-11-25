"""Carrega a usuária média (fictícia) no sistema, pela API do Core.

    python exemplos/usuario-medio/carregar.py            # sistema em http://127.0.0.1:18080
    CORE_URL=http://127.0.0.1:18082 python exemplos/usuario-medio/carregar.py

Faz o que a pessoa faria pelo Claude, com os documentos desta pasta: as contas,
o extrato da conta e a fatura do cartão (OFX), o saldo do FGTS, o salário, o
financiamento, as assinaturas, uma transferência para a corretora e duas
compras de cripto (que passam pela saga, ao preço da corretora).

Tudo fica no perfil "Ana Paula (exemplo)" (ADR-036), separado das contas de
demonstração do perfil Principal: escolha o perfil no pé da barra lateral.

Pode rodar de novo: os ids são fixos, o OFX não duplica (FITID), e o que já
existe não é criado outra vez. Se a Ana foi carregada antes dos perfis, as
contas e o salário dela passam para o perfil dela. Gere os documentos antes:
python gerar.py.
"""

import json
import os
import time
import urllib.error
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
CORE = os.environ.get("CORE_URL", "http://127.0.0.1:18080").rstrip("/")

# Ids fixos: rodar de novo não cria outro perfil, outra conta, outro salário ou
# outro financiamento.
PERFIL = "0193a1c4-0000-7000-8000-00000000a000"
CORRENTE = "0193a1c4-0000-7000-8000-00000000a001"
CORRETORA = "0193a1c4-0000-7000-8000-00000000a002"
CARTAO = "0193a1c4-0000-7000-8000-00000000a003"
FGTS = "0193a1c4-0000-7000-8000-00000000a004"
SALARIO = "0193a1c4-0000-7000-8000-00000000a005"
FINANCIAMENTO = "0193a1c4-0000-7000-8000-00000000a006"


def call(method: str, path: str, body: dict | None = None) -> tuple[int, dict]:
    data = json.dumps(body).encode("utf-8") if body is not None else None
    headers = {"Content-Type": "application/json", "X-Profile-Id": PERFIL}
    req = urllib.request.Request(CORE + path, data=data, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=30) as res:
            raw = res.read()
            return res.status, json.loads(raw) if raw else {}
    except urllib.error.HTTPError as err:
        return err.code, json.loads(err.read() or b"{}")


def step(text: str) -> None:
    print(f"== {text}")


def must(status: int, body: dict, *ok: int) -> dict:
    if status not in ok:
        raise SystemExit(f"falhou ({status}): {body}")
    return body


def main() -> None:
    status, _ = call("GET", "/api/accounts")
    if status != 200:
        raise SystemExit(f"o Core não respondeu em {CORE}: suba o sistema com docker compose up -d")
    if not (HERE / "holerite-2026-11.pdf").exists():
        raise SystemExit("gere os documentos antes: python exemplos/usuario-medio/gerar.py")

    step("perfil")
    out = must(*call("POST", "/api/profiles", {"profileId": PERFIL, "name": "Ana Paula (exemplo)"}), 200, 201)
    print(f"   {out['name']}")

    step("contas")
    for body in [
        # O saldo inicial da corrente é o de 31/08, antes do primeiro dia do extrato.
        {"accountId": CORRENTE, "name": "Conta corrente", "institution": "Banco Exemplo", "type": "checking",
         "openingBalance": "2850.00"},
        {"accountId": CORRETORA, "name": "Corretora", "institution": "Corretora simulada", "type": "brokerage"},
        {"accountId": CARTAO, "name": "Cartão de crédito", "institution": "Banco Exemplo", "type": "credit_card",
         "creditLimit": "4000.00"},
        {"accountId": FGTS, "name": "FGTS", "institution": "Caixa", "type": "fgts"},
    ]:
        out = must(*call("POST", "/api/accounts", body), 200, 201)
        print(f"   {out['name']}: R$ {out['available']}")

    step("extratos OFX (conta corrente e cartão)")
    for account, name in [(CORRENTE, "extrato-conta-2026-09-a-11.ofx"), (CARTAO, "fatura-cartao-2026-11.ofx")]:
        content = (HERE / name).read_bytes().decode("cp1252")
        out = must(*call("POST", f"/api/accounts/{account}/imports", {"content": content, "fileName": name}), 200)
        print(f"   {name}: {out['imported']} novos, {out['duplicates']} já estavam; saldo R$ {out['available']}")

    step("saldo do FGTS (extrato de 10/11)")
    must(*call("POST", f"/api/accounts/{FGTS}/snapshots", {"balance": "23418.57", "asOf": "2026-11-10"}), 201)

    step("salário (holerite de novembro)")
    must(*call("POST", "/api/salaries", {
        "salaryId": SALARIO, "name": "Empresa Exemplo Comércio Ltda", "gross": "5200.00", "net": "4249.34",
        "payDay": 5, "accountId": CORRENTE, "fgts": True, "vacationMonth": 7,
    }), 200, 201)

    step("financiamento habitacional (demonstrativo de 16/11)")
    must(*call("POST", "/api/loans", {
        "loanId": FINANCIAMENTO, "name": "Apartamento", "lender": "Caixa", "system": "sac", "annualRate": "9.85",
        "monthlyFees": "61.47", "originalAmount": "180000.00", "outstanding": "158311.74",
        "remainingMonths": 312, "nextDueDate": "2026-12-15", "asOf": "2026-11-16",
    }), 200, 201)

    # Carregada antes dos perfis, a Ana estava no Principal: o que já existia
    # passa para o perfil dela (com o extrato, as ordens e as assinaturas).
    step("tudo no perfil da Ana")
    for account in (CORRENTE, CORRETORA, CARTAO, FGTS, FINANCIAMENTO):
        must(*call("PUT", f"/api/accounts/{account}/profile", {"profileId": PERFIL}), 200)
    must(*call("PUT", f"/api/salaries/{SALARIO}/profile", {"profileId": PERFIL}), 200)

    step("assinaturas no cartão")
    existing = {s["name"] for s in must(*call("GET", "/api/subscriptions"), 200)["subscriptions"]}
    for name, amount, day in [("Netflix", "44.90", 2), ("Spotify", "21.90", 3)]:
        if name not in existing:
            must(*call("POST", "/api/subscriptions", {
                "accountId": CARTAO, "name": name, "amount": amount, "category": "assinaturas", "billingDay": day,
            }), 201)

    step("cripto: transferência para a corretora e duas compras")
    # Pelas ordens, no Core, e não pela carteira do Analytics, que pode estar
    # um instante atrás (logo depois de as contas mudarem de perfil).
    orders = must(*call("GET", "/api/orders"), 200)["orders"]
    if any(o["accountId"] == CORRETORA and o["status"] == "executed" for o in orders):
        print("   já tem cripto na corretora: nada a comprar")
        return
    corretora = must(*call("GET", f"/api/accounts/{CORRETORA}"), 200)
    if corretora["available"] == "0.00":
        must(*call("POST", "/api/transfers", {
            "fromAccountId": CORRENTE, "toAccountId": CORRETORA, "amount": "2500.00",
            "description": "aporte em cripto", "occurredOn": "2026-11-06",
        }), 201)
    for symbol, amount in [("BTC", "1500.00"), ("ETH", "800.00")]:
        for _ in range(3):  # a corretora falha de propósito, às vezes: tenta de novo
            accepted = must(*call("POST", "/api/orders", {
                "accountId": CORRETORA, "symbol": symbol, "side": "buy", "amount": amount,
            }), 202)
            order = {}
            for _ in range(60):
                order = must(*call("GET", f"/api/orders/{accepted['orderId']}"), 200)
                if order["status"] not in ("reserved", "reversal_requested"):
                    break
                time.sleep(0.5)
            print(f"   {symbol} R$ {amount}: {order['status']}")
            if order["status"] == "executed":
                break

    print('pronto: abra o painel, escolha o perfil "Ana Paula (exemplo)" e veja a Visão geral')


if __name__ == "__main__":
    main()
