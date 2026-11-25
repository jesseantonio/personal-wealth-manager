# personal-wealth-manager

Gestor de patrimônio pessoal local-first em microsserviços:
- contas, FGTS, gastos e assinaturas, com importação de extrato OFX;
- salários, financiamentos com simulação de amortização extra e projeção do patrimônio;
- ordens de cripto simuladas, a preços reais;
- um chat com o Claude no painel, pela sua assinatura, que lê documentos e propõe os lançamentos;
- um servidor MCP local para conversar com a carteira pelo Claude Desktop ou Claude Code.

São serviços em Go e Python, com NATS JetStream, e a AWS é emulada localmente pelo MiniStack.

Trabalho final de Sistemas Distribuídos (FURB). O plano de implementação, fase a fase, está em [`docs/fases.md`](docs/fases.md).

> **Situação:** fases 0 a 7 concluídas.
> - Infraestrutura completa (MiniStack com S3 e Secrets Manager, Postgres, NATS com JetStream), criada só por scripts e verificada.
> - Contratos das mensagens da saga e bibliotecas de confiabilidade (outbox, inbox, consumidor com novas tentativas e DLQ), testadas contra a infraestrutura real.
> - Ordens de compra e de venda atravessam todos os serviços: o Core reserva o saldo ou a quantidade, o Trading Engine executa na corretora simulada e guarda a nota no S3, e o Core, o Analytics e o Notification aplicam o resultado.
> - A saga está completa: compensação quando a corretora falha, prazo, e estorno de execução que chega atrasada. Os oito cenários de falha têm script que provoca e confere.
> - O patrimônio funciona pela API do Core: contas (corrente, poupança, corretora, cartão, FGTS), gastos e receitas, transferências, saldos informados e assinaturas.
> - O Analytics monta os resumos (contas, carteira, patrimônio por dia, gastos por categoria) só a partir dos eventos, e pode ser apagado e remontado a partir do stream.
> - O Collector busca as cotações na corretora simulada (que segue os preços reais da Binance e o dólar comercial) e as taxas do CDI e do IPCA, e a carteira e o patrimônio passam a valor de mercado, sempre com a data da cotação.
> - O painel (React) é servido pelo próprio Core: Visão geral, Carteira, Gastos, Planejamento e Ordens.
> - Depois da fase 7: cotações reais, salários, FGTS, financiamentos, projeção, importação OFX e o servidor MCP para o Claude (ADR-028 a ADR-031).
> - Ainda faltam o envio pelo Telegram e os bônus da fase 8 (tracing no Jaeger e `order.executed` v2).

## Pré-requisitos

| Ferramenta | Versão |
|---|---|
| Docker Desktop com Compose | — |
| Git | — |
| Go | 1.27 |
| Node | LTS atual |
| Python | 3.14 |

Terraform, AWS CLI, CLI do NATS, k6 e `golangci-lint` rodam em contêineres; não precisam ser instalados.

No Windows, rode os scripts pelo **Git Bash**.

## Subir o sistema

```bash
cp .env.example .env
docker compose up -d --build
docker compose ps
```

Antes do primeiro `up`, troque `POSTGRES_ADMIN_PASSWORD` no `.env`. Essa senha só é usada pelo `infra-init`: cada serviço recebe usuário e senha próprios pelo Secrets Manager.

**Na subida:**
- `infra-init` cria o bucket, os segredos, os schemas e os usuários do banco;
- `infra-nats` cria os streams;
- os dois terminam com `Exited (0)`, e os demais contêineres aparecem como `healthy`.

O painel abre em **`http://127.0.0.1:18080`**, servido pelo próprio Core (não há servidor de front). A porta muda com `CORE_PORT` no `.env`. O endereço só responde no próprio computador.

Para conferir a infraestrutura (S3, segredos, permissões de cada usuário no banco e streams):

```bash
scripts/verificar-infra.sh
```

## Usar o painel

Com o sistema no ar e as contas de demonstração criadas (`scripts/seed.sh`), abra `http://127.0.0.1:18080`:

| Tela | O que faz |
|---|---|
| **Visão geral** | Patrimônio com o gráfico por período, pedidos rápidos ao Claude, a sobra do mês, o patrimônio em 10 anos, a próxima parcela, a rosca de onde está o patrimônio, as barras de receitas e gastos, contas, ativos e ordens |
| **Carteira** | Investimentos em dólar, posições e as contas em cartões (limite do cartão, dívidas) |
| **Gastos** | O mês navegável, a rosca por categoria (clique para filtrar), as barras dos últimos 6 meses, os lançamentos de cada conta e as assinaturas |
| **Planejamento** | Projeção de 1 a 30 anos com controles de "e se…?", financiamentos com o progresso e a quitação, simulação de amortização extra com controles deslizantes, salários e FGTS |
| **Ordens** | Cotações ao vivo, a ordem acompanhada passo a passo e o histórico |
| **Estratégia** | Backtest do DCA por ativo (BTC ou ETH), valor, frequência e período, com a rentabilidade de cada ano; os planos DCA e os alertas e ordens deles, com o acerto |
| **Claude** | O chat em tela cheia; ele também abre ao lado de qualquer tela, pelo botão "Pedir ao Claude" |

As telas não têm formulários: criar conta, lançar gasto, importar extrato, cadastrar salário e financiamento,
informar saldo e comprar ou vender é com o Claude, que propõe e espera a sua confirmação (ADR-033). Cada tela tem
pedidos prontos que abrem o chat com a frase escrita.

O topo de toda tela mostra a cotação do dólar comercial, com a hora e a fonte (um ponto amarelo indica preço simulado). O olho, ao lado do valor principal e na barra lateral, esconde todos os valores.

**Perfis (ADR-036):** o avatar no pé da barra lateral (no celular, no topo) troca de perfil, isto é, de pessoa. Cada
perfil tem as próprias contas, salários, ordens e resumos, e o chat com o Claude grava no perfil em que a conversa
foi aberta. Um perfil novo é pedido ao Claude ("Novo perfil, pelo Claude"). Tudo o que existia antes dos perfis, e
tudo o que os scripts criam, fica no perfil **Principal**. O perfil organiza, não protege: não é login.

Depois de atualizar um sistema que já tinha dados para a versão com perfis, remonte uma vez o modelo de leitura
do Analytics, para os gastos já somados ganharem a conta (e o perfil) de cada lançamento:

```bash
scripts/remontar-analytics.sh
```

Os resumos vêm do Analytics, por eventos. Depois de um lançamento, o cabeçalho mostra **"atualizando os resumos…"** até eles alcançarem o que foi gravado no Core. Se o Analytics estiver fora do ar, o aviso vira "resumos atrasados", o que você lançou continua salvo, e os resumos voltam sozinhos.

Para desenvolver o front com recarga automática, com o sistema no ar:

```bash
cd web && npm install && npm run dev
```

As seções abaixo mostram as mesmas operações pela API.

## Fazer uma ordem

Com o sistema no ar, crie as contas de demonstração: uma conta corrente e uma conta de corretora, que recebe R$ 1.000 por transferência.

```bash
scripts/seed.sh
```

O script usa a API do Core, como uma tela usaria. Nada é gravado direto no banco.

Faça uma compra de R$ 100 em BTC. A resposta é **202** com o `orderId`:

```bash
curl -s -X POST http://127.0.0.1:18080/api/orders -H 'Content-Type: application/json' -d '{"accountId":"0193a1c4-0000-7000-8000-00000000000a","symbol":"BTC","side":"buy","amount":"100.00"}'
```

Consulte a ordem até ela chegar a `executed`, trocando `<orderId>` pelo id recebido:

```bash
curl -s http://127.0.0.1:18080/api/orders/<orderId>
```

Sem saldo, a resposta é **409** e nada é reservado. Para voltar o saldo a R$ 1.000, rode `scripts/seed.sh --reset`.

Para vender, informe a quantidade do ativo em vez do valor: `{"accountId":"...","symbol":"BTC","side":"sell","quantity":"0.0001"}`.

Se a corretora não responder até o prazo (`ORDER_TIMEOUT_SECONDS`, 60 s), ou falhar 5 vezes, a ordem termina em `compensated` e o saldo reservado é liberado. Por padrão a corretora simulada falha em 10% das chamadas (`EXCHANGE_FAILURE_RATE` no `.env`), então de vez em quando uma ordem leva um segundo a mais: é a nova tentativa.

Para testar o caminho inteiro de uma vez:

```bash
scripts/smoke.sh
```

O script sobe o sistema com a corretora sem latência e sem falhas, faz uma ordem e confere o resultado:
- no banco de cada serviço: saldo, posição, execução, modelo de leitura e aviso;
- no S3: a nota de corretagem;
- nos logs: o mesmo `correlationId` no Core, no Trading Engine, no Notification e no Analytics;
- o tempo até `executed` (meta: menos de 1 segundo) e a memória total (meta: menos de 400 MB).

Com `--no-up`, ele testa o sistema que já está no ar, sem mexer na configuração.

## Patrimônio: contas, gastos e resumos

Tudo o que as telas Carteira e Gastos fazem também pode ser feito pela API. Os exemplos usam a conta corrente de demonstração (`...00c`) e a de corretora (`...00a`), criadas pelo `scripts/seed.sh`. A descrição completa das rotas está em [`contracts/http/core.openapi.yaml`](contracts/http/core.openapi.yaml) e [`contracts/http/analytics.openapi.yaml`](contracts/http/analytics.openapi.yaml).

Crie uma conta. Os tipos são `checking`, `savings`, `brokerage`, `credit_card` (com `creditLimit`), `fgts` e `pension`. Uma conta com extrato pode nascer com saldo (`"openingBalance":"2500.00"`), que não conta como receita:

```bash
curl -s -X POST http://127.0.0.1:18080/api/accounts -H 'Content-Type: application/json' -d '{"name":"FGTS","institution":"Caixa","type":"fgts"}'
```

Lance um gasto (`expense`) ou uma receita (`income`). Sem saldo, a resposta é **409** e nada muda:

```bash
curl -s -X POST http://127.0.0.1:18080/api/accounts/0193a1c4-0000-7000-8000-00000000000c/transactions -H 'Content-Type: application/json' -d '{"kind":"expense","amount":"59.90","category":"mercado","occurredOn":"2026-11-16"}'
```

Transfira entre contas. A transferência para a corretora aumenta o saldo disponível para ordens:

```bash
curl -s -X POST http://127.0.0.1:18080/api/transfers -H 'Content-Type: application/json' -d '{"fromAccountId":"0193a1c4-0000-7000-8000-00000000000c","toAccountId":"0193a1c4-0000-7000-8000-00000000000a","amount":"500.00","occurredOn":"2026-11-16"}'
```

Informe o saldo de uma conta sem extrato (FGTS, previdência), trocando `<accountId>` pelo id da conta:

```bash
curl -s -X POST http://127.0.0.1:18080/api/accounts/<accountId>/snapshots -H 'Content-Type: application/json' -d '{"balance":"18450.32","asOf":"2026-11-16"}'
```

Cadastre uma assinatura. É só um cadastro: a cobrança de cada mês é lançada como um gasto.

```bash
curl -s -X POST http://127.0.0.1:18080/api/subscriptions -H 'Content-Type: application/json' -d '{"accountId":"0193a1c4-0000-7000-8000-00000000000c","name":"Streaming","amount":"55.90","category":"lazer","billingDay":20}'
```

As listas saem do Core: `GET /api/accounts`, `GET /api/accounts/<accountId>/transactions`, `GET /api/accounts/<accountId>/snapshots` e `GET /api/subscriptions`.

Os **resumos** saem do Analytics, que os monta só a partir dos eventos (CQRS). O Core repassa a chamada:

```bash
curl -s http://127.0.0.1:18080/api/analytics/net-worth
```

```bash
curl -s "http://127.0.0.1:18080/api/analytics/spending?month=2026-11"
```

Também há `GET /api/analytics/accounts`, `GET /api/analytics/holdings` (a carteira a valor de mercado), `GET /api/analytics/prices` e `GET /api/analytics/rates` (CDI e IPCA).

**Cotações:** são reais. A corretora simulada segue o último preço de BTC e ETH em reais na Binance (a cada 5 s) e o dólar comercial da AwesomeAPI (a cada 30 s): APIs públicas, sem chave, e o pedido não leva nenhum dado seu. Sem internet, ela segue com a última cotação, ou com um preço simulado; com `EXCHANGE_PRICE_FEED=simulated` no `.env`, não consulta a internet. O Collector consulta a corretora a cada 10 s (`PRICE_POLL_SECONDS`). Todo valor de mercado vem com a data da cotação (`priceAt`, `pricesAt`): se o Collector parar, o preço fica e a data mostra que ele envelheceu. As taxas do CDI e do IPCA vêm, por padrão, de valores de exemplo que acompanham o serviço; com `RATES_SOURCE=bcb` no `.env`, vêm do Banco Central.

**Consistência eventual:** um resumo pode levar um instante para refletir uma mudança. Toda resposta do Core que muda um saldo traz a `accountVersion` em que a conta ficou, e `/api/analytics/accounts` mostra a versão que o resumo já aplicou: ele alcançou a mudança quando a versão é igual ou maior. Com o Analytics fora do ar, os resumos respondem **502** e o resto da API continua funcionando.

## Planejamento: salário, FGTS, financiamento e projeção

A tela **Planejamento** junta o que entra (salários), o FGTS, as dívidas (financiamentos) e projeta o patrimônio
mês a mês, de 1 a 30 anos, se tudo continuar como está (ADR-029). É uma estimativa, com as hipóteses na tela.

- **Salário:** bruto, líquido, dia do pagamento e carteira assinada. Com carteira assinada, a projeção conta o 13º
  em dezembro, o terço de férias (se informar o mês) e 8% do bruto indo para o FGTS, que rende 3% ao ano.
- **Financiamento** (o da Caixa, por exemplo): sistema (SAC ou Price), taxa efetiva ao ano, encargos e, do
  demonstrativo, o saldo devedor de hoje, as parcelas que faltam e o próximo vencimento. Ele vira uma conta de
  dívida e entra no patrimônio. Atualize o saldo devedor com o demonstrativo de tempos em tempos.
- **Simular amortização extra:** com dinheiro ou com o FGTS, diminuindo o prazo ou a parcela. Mostra os juros que
  deixa de pagar e a quitação nova.

```bash
curl -s -X POST http://127.0.0.1:18080/api/loans -H 'Content-Type: application/json' -d '{
  "name": "Apartamento", "lender": "Caixa", "system": "sac", "annualRate": "8.47", "monthlyFees": "62.30",
  "outstanding": "245000.00", "remainingMonths": 300, "nextDueDate": "2026-12-10", "asOf": "2026-11-16"}'
```

```bash
curl -s "http://127.0.0.1:18080/api/analytics/projection?months=120&expenses=4500"
```

## Estratégia DCA: backtest, alertas e ordens

A tela **Estratégia** testa o DCA (comprar o mesmo valor em datas fixas, sem olhar o preço) com os fechamentos
diários reais da Binance desde outubro de 2020: escolha o ativo, o valor, a frequência e o período, e veja quanto
teria investido, quanto valeria hoje, a taxa ao ano, a comparação com investir tudo no começo e a rentabilidade de
cada ano ao lado da variação do ativo. É um teste com o passado, não uma recomendação (ADR-037).

Um **plano DCA**, pedido ao Claude, gera um sinal em cada data: no modo alerta, um aviso; no modo compra, uma
compra proposta, que aparece na Estratégia (com um selo no menu) esperando você **aprovar** ou **dispensar**. Nada
é comprado sem a aprovação; aprovada, a ordem sai pela saga, na corretora simulada. Cada data gera um sinal só,
mesmo com o Core reiniciando, e cada compra é decidida uma vez só. A tela mostra os alertas e o acerto de cada um
(o preço do alerta contra o de agora). Pela API:

```bash
curl "http://127.0.0.1:18080/api/analytics/strategy/backtest?symbol=BTC&amount=500.00&years=3"
```

```bash
curl -X POST http://127.0.0.1:18080/api/dca-plans/<planId>/run
```

```bash
curl -X POST http://127.0.0.1:18080/api/dca-signals/<signalId>/approve
```

## Importar extrato (OFX)

Na tela **Gastos**, em "Importar extrato", escolha a conta e o arquivo OFX exportado pelo banco ou pelo cartão
(ADR-030). O arquivo é lido no navegador e não sai do computador. Cada transação vira um lançamento, com a categoria
escolhida pela descrição. Importar o mesmo extrato de novo não duplica nada, e se um gasto deixaria a conta sem
saldo, nada entra: confira o saldo inicial da conta antes do primeiro dia do extrato. A resposta mostra o saldo
final do banco, para comparar.

## Usuária de exemplo

Em [`exemplos/usuario-medio/`](exemplos/usuario-medio/) há documentos de uma pessoa fictícia (holerite, extrato do
FGTS, demonstrativo do financiamento, extratos OFX) e um script que a carrega no sistema, com duas compras de
cripto: `python exemplos/usuario-medio/carregar.py`. Ela entra no perfil **Ana Paula (exemplo)**, separada das
contas de demonstração. Os mesmos documentos servem para testar o chat com o Claude.

## Conversar com o Claude no painel

A tela **Claude** (o ícone com o anel, na barra lateral) é um chat com o Claude que usa a **sua assinatura** (Pro,
Max ou superior), sem chave de API (ADR-032). Mande o holerite, o extrato do FGTS, o demonstrativo do financiamento
(PDF ou foto) ou um extrato OFX: o Claude lê, tira os números e **propõe** os lançamentos. Cada proposta aparece com
os valores, e só é gravada quando você clica em "Confirmar e gravar".

Para conectar:

1. Num terminal com o Claude Code instalado e conectado à sua conta, rode `claude setup-token`.
2. Autorize no navegador; ele mostra um token, que vale um ano.
3. Na tela Claude, cole o token e clique em Conectar. Ele é testado e guardado no Secrets Manager do sistema.

O Claude Code roda dentro do contêiner `assistant`, só com a leitura dos anexos e as ferramentas da carteira. O
anel fica verde quando a assinatura está conectada. O que você manda no chat, e o que o Claude lê da carteira para
responder, vai para a Anthropic, como em qualquer conversa, e conta no limite de uso da sua assinatura.

## Conectar o Claude (MCP)

O servidor MCP (ADR-031) dá ao Claude ferramentas para ler e lançar na carteira: patrimônio, gastos, projeção,
simulação de amortização, salários, financiamentos, saldos e extratos. Ele roda no seu computador, iniciado pelo
próprio Claude, e só conversa com a API do Core: nada é hospedado e nenhuma porta é aberta. As ferramentas que
gravam pedem a sua confirmação.

O jeito mais fácil de lançar o que está em PDF (holerite, extrato do FGTS, demonstrativo da Caixa): mande o arquivo
ao Claude e peça para cadastrar. Ele mostra os números e grava depois que você confirma.

Com o sistema no ar, construa a imagem uma vez:

```bash
docker compose --profile mcp build mcp
```

- **Claude Code:** o `.mcp.json` da raiz do repositório já configura o servidor `carteira`. Abra o Claude Code na
  pasta do projeto e aprove o servidor.
- **Claude Desktop:** em Configurações → Desenvolvedor → Editar configuração, acrescente (com o caminho da pasta):

```json
{
  "mcpServers": {
    "carteira": {
      "command": "docker",
      "args": ["compose", "--project-directory", "C:/caminho/personal-wealth-manager",
               "--profile", "mcp", "run", "--rm", "-T", "mcp"]
    }
  }
}
```

O servidor usa o perfil Principal. Para outro perfil, acrescente `"-e", "PROFILE_ID=<id do perfil>"` antes de
`"mcp"` nos argumentos (os ids estão em `GET /api/profiles`).

**Privacidade:** o sistema continua local, mas o que o Claude lê pelas ferramentas vai na conversa para a Anthropic,
como qualquer mensagem sua. As ferramentas devolvem só os números da carteira; o sistema não guarda senhas nem
números de conta.

## Provocar as falhas

Cada cenário tem um script que **provoca a falha e confere o resultado** nos bancos, no broker e nos logs. Rode com o sistema no ar; no fim, o script devolve o sistema à configuração do `.env`.

| Cenário | Script | O que provoca | O que confere |
|---|---|---|---|
| F1 Compensação | `scripts/falhas/f1-compensacao.sh` | Corretora falhando sempre | 5 tentativas, `order.failed`, ordem `compensated`, saldo liberado, usuário avisado |
| F2 Serviço morre no meio | `scripts/falhas/f2-kill.sh` | `docker kill` na réplica do Trading Engine que está com a ordem | Reentrega para a outra réplica; ordem `executed` uma única vez |
| F3 Mensagem duplicada | `scripts/falhas/f3-duplicada.sh` | 5 cópias do comando e do evento de uma ordem | O broker descarta as cópias com o mesmo `Nats-Msg-Id`; sem o cabeçalho, a inbox descarta. Um único efeito |
| F4 Mensagem venenosa | `scripts/falhas/f4-venenosa.sh` | Comando com payload inválido | 5 tentativas e DLQ; uma ordem válida feita em seguida é executada |
| F5 Corrida pelo recurso | `scripts/falhas/f5-corrida.sh` | 100 compras de R$ 100 ao mesmo tempo (k6), com R$ 1.000 | Exatamente 10 respostas 202 e 90 respostas 409; nenhum centavo a mais ou a menos |
| F6 Broker fora do ar | `scripts/falhas/f6-broker.sh` | NATS parado por 30 s, com ordens chegando | O Core aceita as ordens; na volta, a outbox é publicada e todas terminam |
| F7 Resposta tardia | `scripts/falhas/f7-tardia.sh` | Corretora mais lenta que o prazo da ordem | `compensated`, depois `reversed`, com a diferença registrada |
| F8 Escala horizontal | `scripts/falhas/f8-escala.sh` | 3 réplicas do Trading Engine e 30 ordens | Carga dividida entre as réplicas, sem execução duplicada |
| Venda | `scripts/falhas/venda-corrida.sh` | Venda com a corretora falhando; 20 vendas ao mesmo tempo | Quantidade devolvida; exatamente 10 vendas aceitas |
| Collector parado | `scripts/falhas/collector-parado.sh` | O Collector é parado e religado, com uma posição na carteira | Uma ordem nova é executada; os resumos mostram a última cotação e a data dela; na volta, nenhuma cotação ou taxa repetida |
| Reconstrução (CQRS) | `scripts/falhas/reconstrucao-analytics.sh` | O schema do Analytics e os consumidores dele são apagados | O Analytics relê o stream desde o início e monta as mesmas visões, linha por linha |

A reconstrução só deve rodar num ambiente novo (pelo `run-all.sh`): o stream guarda os eventos por 7 dias, e o que já saiu dele não volta. O script confere isso antes de apagar qualquer coisa.

O F1 e o F4 encurtam a espera entre as tentativas para caberem em segundos. O padrão é 1 s, 5 s, 15 s e 30 s.

Para rodar todos, cada um a partir de um ambiente novo:

```bash
scripts/falhas/run-all.sh
```

Esse comando usa um ambiente separado (projeto `pwm-falhas`, Core na porta 18081), que é apagado e recriado antes de cada cenário. O sistema principal e os dados dele não são tocados. Leva cerca de dez minutos. Para rodar só alguns: `scripts/falhas/run-all.sh f1 f7`.

## Tracing (Jaeger)

Uma ordem atravessa Core, NATS, Trading Engine, corretora simulada, Analytics e Notification, e o Jaeger mostra
esse caminho como um trace só (ADR-016 e ADR-038). Para ligar e conferir:

```bash
scripts/tracing.sh
```

O script sobe o Jaeger (perfil `tracing` do compose), religa os serviços mandando os spans para ele, faz uma
ordem de R$ 10 na corretora de demonstração e confere que o trace dela passou pelos cinco serviços. No fim, mostra
o endereço do trace. A tela fica em **`http://127.0.0.1:16686`** (procure pelo serviço `core`, operação
`POST /api/orders`). O tracing fica ligado até:

```bash
scripts/tracing.sh --desligar
```

## Versões de eventos

O `order.executed` existe em duas versões ao mesmo tempo (ADR-038). A v1 continua em `evt.order.executed`, lida
pelo Core, pelo Analytics e pela nota de corretagem. A v2, com a moeda e o total que a ordem movimentou na conta,
sai em `evt.order.executed.v2`, na mesma transação, e é lida pelo Notification. Cada versão tem o próprio assunto:
quem lê uma nunca recebe a outra, e o efeito nunca é aplicado duas vezes.

## Derrubar

Para derrubar, mantendo os dados:

```bash
docker compose down
```

Para apagar tudo e recriar do zero:

```bash
docker compose down -v
```

## Verificar o código

```bash
scripts/check.sh
```

O script roda, sem precisar de infraestrutura:
- a conferência de que os tipos gerados estão em dia com `contracts/`;
- `gofmt`, `go vet` e `go test` em todos os módulos Go;
- `golangci-lint` em contêiner;
- `ruff` e `pytest` no Analytics, criando o `.venv` na primeira vez;
- no front: a conferência de que os tipos da API estão em dia com `contracts/http/`, `tsc`, os testes (`vitest`) e o build.

O repositório é um workspace Go (`go.work`), em que `go test ./...` na raiz **não funciona**. Use o caminho de import:

```bash
go test github.com/jesseantonio/personal-wealth-manager/...
```

## Testes de integração

```bash
scripts/test-integration.sh
```

Rodam contra o Postgres, o NATS e o MiniStack de verdade. O script sobe a infraestrutura com as portas publicadas em `127.0.0.1` e roda os testes de Go e de Python: as bibliotecas, as rotas da API do Core (`services/core/internal/apitest`), e as projeções e os endpoints de leitura do Analytics. Alguns testes param e religam os contêineres do NATS e do Postgres, para provar que a outbox e os consumidores sobrevivem à queda do broker e do banco.

Para rodar só uma parte:

```bash
scripts/test-integration.sh go -run TestOutboxDrains -v
```

```bash
scripts/test-integration.sh python
```

## Contratos

Os JSON Schemas de `contracts/` são a fonte da verdade das mensagens. Depois de criar ou mudar um schema, gere os tipos de Go e de Python:

```bash
scripts/gen-contracts.sh
```

## Estrutura

```text
contracts/      JSON Schemas das mensagens (envelope e payloads), os tipos Go gerados e o OpenAPI de cada API (http/)
libs/go/        config, db, envelope, outbox, inbox, natsx, tracing, health, logging, money, svc
services/       core, collector, trading, notification, exchange-sim (Go) e analytics (Python)
web/            o painel (React + Vite + TypeScript), compilado e embutido no binário do Core
infra/          terraform (S3 e segredos), init (infra-init), postgres (schemas e usuários), nats (streams)
scripts/        check.sh, test-integration.sh, verificar-infra.sh, gen-contracts.sh, seed.sh, smoke.sh, falhas/ (um script por cenário)
docs/           ADRs e fases de implementação
```
