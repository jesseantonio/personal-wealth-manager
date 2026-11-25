# Usuária média (fictícia)

Documentos de uma pessoa inventada, **Ana Paula Exemplo**, para testar o chat com o Claude e para encher o sistema
com dados realistas. Todos dizem no próprio arquivo que são fictícios; nenhum dado é real.

| Arquivo | O que é |
|---|---|
| `holerite-2026-11.pdf` | Holerite de novembro: bruto R$ 5.200,00, líquido R$ 4.249,34, FGTS do mês R$ 416,00, CLT |
| `extrato-fgts-2026-11.pdf` | Extrato do FGTS: saldo de R$ 23.418,57 em 10/11/2026 |
| `demonstrativo-financiamento-2026-11.pdf` | Financiamento habitacional SAC: R$ 180 mil financiados, saldo devedor de R$ 158.311,74, 312 parcelas, 9,85% ao ano |
| `extrato-conta-2026-09-a-11.ofx` | Extrato da conta corrente de setembro a 16 de novembro (salário, mercado, energia, prestação…), em windows-1252 |
| `fatura-cartao-2026-11.ofx` | Fatura do cartão de novembro (Netflix, Spotify, Uber, compras) |
| `gerar.py` | Gera os cinco arquivos acima, sem biblioteca |
| `carregar.py` | Carrega tudo no sistema pela API do Core, mais duas compras de cripto (BTC e ETH) |

## Carregar de uma vez

Com o sistema no ar:

```bash
python exemplos/usuario-medio/gerar.py
```

```bash
python exemplos/usuario-medio/carregar.py
```

Cria a conta corrente (com o saldo de antes do extrato), a corretora, o cartão e o FGTS; importa os dois OFX;
informa o saldo do FGTS; cadastra o salário, o financiamento e as assinaturas; transfere R$ 2.500 para a
corretora e compra R$ 1.500 de BTC e R$ 800 de ETH, pela saga, ao preço da corretora. Pode rodar de novo: nada é
duplicado. Para outro endereço: `CORE_URL=http://127.0.0.1:18082 python exemplos/usuario-medio/carregar.py`.

Tudo entra no perfil **Ana Paula (exemplo)** (ADR-036), separado das contas de demonstração do perfil
Principal. No painel, escolha o perfil pelo avatar no pé da barra lateral. Se a Ana foi carregada antes de
existirem perfis, rodar o `carregar.py` de novo passa as contas e o salário dela para o perfil dela.

## Ou pelo Claude

Numa conversa nova na tela **Claude** do painel, anexe um documento por vez e peça para lançar, por exemplo
"segue meu holerite". O Claude lê o arquivo e propõe o cadastro; você confere os números e confirma.

O histórico diário do patrimônio (o gráfico de linha da Visão geral) conta a partir do dia em que os dados
entram no sistema: ele ganha pontos dia a dia.
