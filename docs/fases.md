# Fases de implementação

Como construir o sistema do zero, validando cada passo antes de seguir. Cada fase tem:
- um **objetivo**;
- o **que fazer**;
- um **critério de pronto** verificável por comando: um script que passa ou falha, não uma opinião.

---

## Como desenvolver e validar

Sete princípios valem para todas as fases.

1. **Infraestrutura antes de código.** Se o MiniStack, o NATS ou o banco não funcionarem como esperado, é melhor descobrir antes de escrever qualquer serviço.
2. **Contratos antes de implementação.** A mensagem é a interface entre serviços. Definida no JSON Schema e com tipos gerados, cada pessoa trabalha no seu serviço sem esperar as outras.
3. **Mecanismos de confiabilidade escritos uma vez só.** Outbox, inbox, conexão ao NATS, padrão de consumidor e DLQ ficam em `libs/go`, testados isoladamente. Os serviços só usam. Se cada serviço reimplementar a inbox, cada um terá um bug diferente.
4. **Esqueleto ponta a ponta antes de funcionalidade.** Primeiro uma ordem atravessa o sistema inteiro do jeito mais simples possível. Depois cada parte é aprofundada. Problemas de integração aparecem no início, não no fim.
5. **Cada mecanismo entra junto com o teste da falha que ele resolve.** A compensação entra com o script do F1, a inbox com o do F3, e assim por diante. Um mecanismo sem a falha provocada é um mecanismo que não se sabe se funciona.
6. **Regressão a cada fase.** A partir da fase 4, `scripts/falhas/run-all.sh` roda todos os cenários. Nenhuma fase termina com um cenário que antes passava e agora falha.
7. **Logs com `correlationId` desde a primeira linha.** Num sistema distribuído, seguir uma ordem pelos logs de todos os serviços é a principal ferramenta de depuração.

```text
0 Fundação ─► 1 Infraestrutura ─► 2 Contratos e libs ─► 3 Esqueleto ponta a ponta
                                                              │
                                                              ▼
              8 Bônus ◄─ 7 Front ◄─ 6 Collector ◄─ 5 Patrimônio ◄─ 4 Saga e falhas
```

As fases 0 a 4 são sequenciais e formam a base. Depois da fase 4, as fases 5, 6 e 7 podem andar em paralelo, cada pessoa num serviço, desde que os contratos estejam definidos.

---

## Fase 0 · Fundação do repositório

**Objetivo:** um repositório onde qualquer integrante clona, compila e roda os testes, mesmo que ainda não haja funcionalidade.

**O que fazer:**
- Estrutura de pastas combinada pelo grupo, com `go.work` ligando `libs/go` e um módulo vazio por serviço Go.
- `services/analytics` com `pyproject.toml` ou `requirements.txt` e um `main.py` vazio.
- `.gitignore` (inclui `.env`, `node_modules`, `dist`, `terraform.tfstate*`), `.editorconfig` e `.env.example`.
- Um `Dockerfile` por serviço, já no padrão final (duas etapas e distroless), com um `main` que só sobe `/health`.
- Opcional: GitHub Actions rodando `go build ./...`, `go test ./...` e `pytest` a cada push.

**Critério de pronto:**
- `scripts/check.sh` passa: `gofmt`, `go vet`, `go test`, `golangci-lint`, `ruff` e `pytest`.
- `docker compose up -d --build` deixa todos os serviços `healthy`.

Com `go.work`, `./...` na raiz não funciona. Use o caminho de import `github.com/jesseantonio/personal-wealth-manager/...`.

---

## Fase 1 · Infraestrutura local

**Objetivo:** `docker compose up` sobe a infraestrutura inteira, criada só por scripts, e um script prova que tudo funciona.

> **Concluída.** O teste do MiniStack mostrou que o RDS dele não serve para este projeto: o banco fica atrelado à vida do MiniStack e exposto em `0.0.0.0`. O Postgres virou um contêiner do compose (ADR-019).

**O que foi feito:**
- `docker-compose.yml` com **MiniStack** (S3 e Secrets Manager), **Postgres 18** e **NATS** com JetStream, todos com volumes persistentes.
- **`infra-init`** (imagem própria com Terraform, psql e AWS CLI), que roda uma vez e termina:
  1. `terraform apply` em `infra/terraform`:
     - bucket S3 `pwm-notes`;
     - senhas aleatórias e segredos `pwm/db/<serviço>`;
     - `pwm/telegram`, só se `TELEGRAM_BOT_TOKEN` estiver no `.env`;
  2. `infra/postgres/base.sql` e `service.sql`: schemas `core`, `market`, `analytics`, `trading` e `notification`, um usuário dono de cada schema, sem acesso aos outros nem ao `public`.
- **`infra-nats`** (imagem `nats-box`): cria ou atualiza os streams `CMD` (fila de trabalho), `EVT` (por limites, 7 dias) e `DLQ` (30 dias) a partir de `infra/nats/streams/*.json`.
- Os serviços só sobem depois que `infra-init` e `infra-nats` terminam com sucesso (`service_completed_successfully`). Os dois podem rodar de novo a cada `up` sem efeito colateral.
- **Limites desde o início** (ADR-018):
  - `mem_limit` em todos os contêineres;
  - rotação de logs;
  - Postgres com `max_connections=30` e `shared_buffers=64MB`;
  - JetStream com `max_memory_store` de 32 MB e limite de tamanho por stream.

O Jaeger fica para a fase 8.

**Critério de pronto:** `scripts/verificar-infra.sh` confere, e falha se algo não bater:
- o bucket existe e aceita gravar e ler um objeto;
- cada segredo existe;
- cada usuário do banco se conecta, lê o próprio schema e **recebe "permissão negada"** ao tentar ler outro;
- os três streams do NATS existem com a retenção certa;
- `docker compose down -v && docker compose up` recria tudo do zero, sem passos manuais.

**Verificado:**
- 25 de 25 itens OK;
- apagar um segredo faz o script falhar com código 1, e o próximo `up` o recria;
- a recriação do zero funciona;
- a pilha inteira usa ~145 MB.

---

## Fase 2 · Contratos e bibliotecas compartilhadas

**Objetivo:** os blocos de confiabilidade prontos, testados contra Postgres e NATS de verdade, antes de qualquer regra de negócio.

> **Concluída e revisada.**
> - O mecanismo de novas tentativas e de DLQ ficou diferente do planejado: quem decide é o consumidor, não o aviso de entregas máximas do servidor (ADR-020).
> - Uma revisão do código corrigiu o que poderia falhar na demonstração, como uma queda do banco mandar mensagens boas para a DLQ (ADR-021).
> - O `contracts/` virou também um módulo Go, que embute os schemas.

**O que fazer:**
- **Contratos** em `contracts/`:
  - `envelope.schema.json`;
  - os schemas das mensagens da saga: `order.execution.requested`, `order.executed`, `order.failed`, `order.compensated`, `order.reversal.requested`, `order.reversed`.
- **`scripts/gen-contracts`:** gera os tipos Go e os modelos pydantic. Os tipos gerados não são editados à mão.
- **`libs/go`:**

| Pacote | Responsabilidade |
|---|---|
| `config` | Lê as variáveis de ambiente e busca credenciais no Secrets Manager |
| `db` | Pool do pgx a partir do segredo; roda as migrações goose do próprio schema |
| `envelope` | Cria, serializa e valida o envelope e o payload contra o schema |
| `outbox` | `Write(tx, msg)` dentro da transação do chamador. O publicador em segundo plano usa `FOR UPDATE SKIP LOCKED` e `Nats-Msg-Id`, é acordado por `LISTEN/NOTIFY` e lê a cada 1 s como reserva (ADR-018) |
| `inbox` | `Handle(ctx, msg, fn)`: abre a transação, insere na inbox, chama `fn(tx)` se a mensagem é nova, faz commit e só então `Ack` |
| `natsx` | Conexão com reconexão infinita e `Consume`, o consumidor no padrão do projeto: 5 tentativas com espera crescente (`NakWithDelay`), cópia para `dlq.<tipo>` na última falha, prazo renovado enquanto o handler roda (ADR-020) |
| `health` | `/health`, `/ready` e o subcomando `healthcheck` |
| `logging` | `slog` em JSON com `service`, `correlationId` e `messageId` |
| `tracing` | Inicializa o OpenTelemetry e injeta e extrai o `traceparent` nos cabeçalhos NATS |

- O equivalente mínimo em Python dentro do Analytics: envelope, inbox e consumidor.

**Critério de pronto:** os testes de integração (`scripts/test-integration.sh`), rodando contra o compose da fase 1, provam que:
- uma mensagem gravada na outbox é publicada **uma vez** e chega ao consumidor;
- a mesma mensagem entregue 5 vezes executa o efeito **uma vez**;
- um erro dentro de `fn` desfaz o efeito **e** o registro na inbox, e a mensagem é reentregue;
- uma mensagem que falha 5 vezes vai parar no stream `DLQ`;
- com o NATS parado, a outbox acumula; quando ele volta, o publicador reconecta e drena tudo;
- uma mensagem gravada na outbox é publicada em **menos de 100 ms** (o `NOTIFY` funcionando), e continua sendo publicada mesmo com o `LISTEN` desligado (a leitura de reserva funcionando).

**Verificado:**
- 41 testes em Go e 24 em Python (14 unitários e 10 de integração), todos passando, em execuções repetidas;
- do commit à publicação pela outbox: menos de 10 ms;
- 3 réplicas do publicador e 300 mensagens: nenhuma publicada duas vezes;
- com o NATS parado, 20 mensagens ficam na outbox; ao religar, saem todas e o consumidor volta sozinho;
- um consumidor que morre no meio tem a mensagem reentregue a outra réplica;
- 3 réplicas do mesmo consumidor dividem 30 mensagens em 10, 10 e 10;
- com o Postgres parado, a mensagem fica retida e é processada quando ele volta, sem gastar tentativas e sem DLQ (Go e Python);
- o serviço morre depois do commit e antes do Ack: a mensagem volta, e o efeito continua único;
- um handler travado libera a mensagem para outra réplica depois do tempo máximo;
- um consumidor apagado no servidor é recriado em cerca de 1 segundo;
- uma mensagem que o broker recusa não trava as seguintes na outbox;
- o usuário real de um serviço migra o próprio schema e é barrado nos outros.

Essa fase já valida, em miniatura, R1, R4, R6, F2, F3, F4, F6 e F8. As próximas só reaproveitam esse trabalho.

---

## Fase 3 · Esqueleto ponta a ponta

**Objetivo:** uma ordem de compra atravessa o sistema inteiro pelo caminho feliz, usando os mecanismos reais da fase 2.

> **Concluída.** O que mudou em relação ao plano (ADR-022):
> - a API do Core fica em `/api/...` (`POST /api/orders`, `GET /api/orders/{id}`), porque o Core também serve as telas do front;
> - uma compra de R$ 100 executa um pouco abaixo disso (a corretora desconta a taxa e arredonda a quantidade para baixo). O critério do saldo virou: o que saiu do disponível é o valor executado mais a taxa, e nada fica reservado;
> - o Trading Engine já grava a nota de corretagem no S3, consumindo o próprio `order.executed`;
> - as APIs HTTP ganharam contrato em `contracts/http/`, e os tipos da API da corretora são compartilhados (`contracts/exchangeapi`);
> - `svc.Main` passou a cuidar de banco, migrações, NATS, outbox e inbox: um serviço novo só declara as rotas e os consumidores.

**O que fazer:**
- **Corretora simulada** (`exchange-sim`):
  - `POST /orders`, idempotente por `clientOrderId`;
  - `GET /price/{symbol}`, com preço em passeio aleatório;
  - `EXCHANGE_LATENCY_MS`, `EXCHANGE_LATENCY_JITTER_MS` e `EXCHANGE_FAILURE_RATE` já funcionando (R5).
- **Core:**
  - migração mínima: `cash_balance`, `asset`, `orders`, `order_status_history`, `outbox`, `inbox`;
  - script de dados iniciais com uma conta na corretora e R$ 1.000;
  - `POST /api/orders` com o `UPDATE` condicional e a gravação na outbox na mesma transação, respondendo 202 ou 409;
  - `GET /api/orders/{id}`;
  - consumidor de `order.executed`.
- **Trading Engine:** consome `order.execution.requested`, chama a corretora, grava `execution` e publica `order.executed`. Ainda sem tratar falhas.
- **Notification:** consome `order.executed` e registra o aviso no log.
- **Analytics:** consome `order.executed` pela inbox Python e atualiza uma visão mínima.
- O `traceparent` já atravessa tudo, mesmo sem o Jaeger visível.

**Critério de pronto:** `scripts/smoke.sh`:
1. cria uma ordem de R$ 100 e recebe 202;
2. consulta `GET /api/orders/{id}` até ver `executed` (com tempo limite);
3. confere nos bancos: o saldo disponível caiu exatamente o valor executado mais a taxa e nada ficou reservado; a posição aumentou a quantidade executada; há uma linha em `trading.execution`, a nota no S3, o negócio no Analytics e um aviso no Notification;
4. confere que o mesmo `correlationId` aparece no log do Core, do Trading, do Notification e do Analytics;
5. com `EXCHANGE_LATENCY_MS=0`, a ordem chega a `executed` em **menos de 1 segundo**;
6. `docker stats` mostra o sistema inteiro dentro da meta de memória (menos de 400 MB).

**Verificado:**
- `scripts/smoke.sh` passa nas 16 conferências;
- da criação da ordem a `executed`: cerca de 15 ms, com a corretora sem latência;
- memória do sistema inteiro, com 2 réplicas do Trading Engine: cerca de 290 MiB;
- a API recusa o que deve: 409 sem saldo (a ordem fica `rejected`), 422 para valor, ativo ou conta inválidos, 404 para ordem inexistente;
- o ambiente recriado do zero (`docker compose down -v` e `scripts/smoke.sh`) passa;
- 30 ordens simultâneas de R$ 100 com R$ 1.000 de saldo: 10 respostas 202, 20 respostas 409, saldo final 0, 10 execuções divididas entre as duas réplicas;
- com o S3 parado, a ordem é executada, a nota fica retida e sobe quando ele volta, sem DLQ;
- com a corretora parada, cada falha conta como tentativa; quando ela volta, a ordem é executada uma única vez.

**Fica para a fase 4** (apareceu na revisão desta fase):
- o handler não sabe em que tentativa está, e precisa saber para publicar `order.failed` na última. A mudança é no `inbox.HandlerFunc`, não em cada serviço;
- o Trading Engine mantém a transação da inbox aberta enquanto espera a corretora. Chamar a corretora antes de abrir a transação libera a conexão;
- a validação de valor do Core e a da corretora são duas implementações. A venda vai precisar de uma terceira (quantidade), então vale uma só em `libs/go`;
- os scripts de falha vão precisar esperar todos os serviços ficarem prontos, não só o Core.

---

## Fase 4 · Saga completa e cenários de falha

**Objetivo:** todos os caminhos da saga e os oito cenários de falha funcionando, cada um com seu script de verificação.

> **Concluída.** O que mudou em relação ao plano (ADR-023):
> - o prazo padrão da ordem passou de 30 para 60 s, para ficar acima do prazo de reentrega do NATS;
> - depois do prazo, o Trading Engine não executa mais a ordem: só pergunta à corretora se uma tentativa anterior foi executada;
> - o handler recebe o número da tentativa, e as chamadas à corretora e ao S3 saem de dentro da transação do banco;
> - o F1 e o F4 encurtam a espera entre as tentativas (`RETRY_BACKOFF_MS`), para caberem em segundos. As 5 tentativas continuam;
> - o F5 confere a reserva logo depois da rajada (disponível 0, R$ 1.000 reservados) e, no fim, que não sobrou nem faltou um centavo. O disponível final não é exatamente 0, porque cada compra devolve uns centavos de sobra;
> - `run-all.sh` roda num ambiente separado (`pwm-falhas`), para nunca apagar os dados do sistema principal;
> - o envio pelo Telegram ainda não foi ligado: os avisos saem no log e ficam em `notification.sent_message`.
>
> **Revisada.** O que a revisão mudou:
> - um handler em dois passos (`ConsumePrepared`) consulta a inbox **antes** de chamar a dependência. Sem isso, a reentrega de um comando já encerrado com `order.failed` (o Ack se perdeu depois do commit) executaria a ordem na corretora, e o resultado seria descartado como repetição;
> - o verificador de prazo compensa cada ordem na própria transação: uma ordem com problema não prende o saldo das outras, e o aviso volta ao log de minuto em minuto;
> - só os status 400 e 422 da corretora são recusa (`contracts/exchangeapi`). Qualquer outro que não seja 200 é falha passageira e gasta uma tentativa;
> - um prazo zero ou negativo (`ORDER_TIMEOUT_SECONDS`, `EXCHANGE_HTTP_TIMEOUT_MS`) derruba o serviço na partida, com mensagem clara (`config.PositiveSeconds`, `config.PositiveMillis`);
> - os cenários de falha passaram a usar auxiliares comuns de `scripts/lib.sh`, e cada um informa só o que provoca: a corretora sobe sem latência e sem falhas por padrão;
> - `run-all.sh` derruba o ambiente separado mesmo se for interrompido.

Faça **um passo de cada vez**, sempre com o script da falha correspondente no mesmo passo.

| Passo | O que implementar | Validação |
|---|---|---|
| 4.1 | `order.failed` depois da última tentativa; compensação no Core (libera saldo, `compensated`, publica `order.compensated`); Notification avisa | `f1-compensacao`: com `EXCHANGE_FAILURE_RATE=1`, a ordem fica `compensated` e o saldo volta a R$ 1.000 |
| 4.2 | Republicação manual da mesma mensagem | `f3-duplicada`: 5 publicações do mesmo `messageId` resultam em 1 execução e 1 baixa de saldo |
| 4.3 | Confirmação só depois do commit; reentrega pelo `ack_wait` | `f2-kill`: `docker kill` numa réplica do Trading durante a execução; a ordem termina `executed` uma única vez |
| 4.4 | Validação de schema no consumidor e envio para a DLQ | `f4-venenosa`: um payload inválido vai para `DLQ` depois de 5 tentativas, e uma ordem válida enviada logo depois é executada normalmente |
| 4.5 | Nada novo, se a fase 2 estiver certa | `f5-corrida`: k6 com 100 `POST /api/orders` simultâneos de R$ 100: exatamente 10 respostas 202, 90 respostas 409 e `available = 0` |
| 4.6 | Nada novo, se a fase 2 estiver certa | `f6-broker`: `docker stop nats` por 30 s com ordens chegando; ao voltar, todas terminam num estado final e nenhuma fica presa |
| 4.7 | Verificador de prazo no Core; estorno (`order.reversal.requested`, venda ao preço atual, `order.reversed`, `reversal_result`) | `f7-tardia`: com latência maior que `ORDER_TIMEOUT_SECONDS`, a ordem fica `compensated` e depois `reversed`, com a diferença registrada |
| 4.8 | Trading Engine com `deploy.replicas` | `f8-escala`: com `--scale trading=3`, 30 ordens são divididas entre as réplicas (visível pelo campo `service.instance` no log) sem execução duplicada |
| 4.9 | Ordem de venda: reserva da quantidade em `position` com o mesmo `UPDATE` condicional | `venda-corrida`: 20 vendas simultâneas de 0,1 com posição de 1,0 resultam em exatamente 10 aceitas |

**Critério de pronto:** `scripts/falhas/run-all.sh` roda todos os cenários do zero (`docker compose down -v` antes de cada um) e todos passam. **A partir daqui, esse comando roda ao fim de toda fase.**

**Verificado:**
- `scripts/falhas/run-all.sh` passa nos nove cenários, cada um a partir de um ambiente novo, em cerca de 7 minutos;
- F1: 5 tentativas, `order.failed`, ordem `compensated`, saldo de volta a R$ 1.000, dois avisos ao usuário, nada na DLQ;
- F2: a réplica morta com a ordem na mão não causa efeito duplicado; a outra réplica conclui depois da reentrega;
- F3: o broker descarta 10 publicações com `Nats-Msg-Id` repetido; sem o cabeçalho, a inbox de cada serviço descarta as 5 cópias;
- F4: o comando inválido vai para a DLQ na 5ª tentativa, com o motivo nos cabeçalhos, e uma ordem válida é executada enquanto isso;
- F5: 10 respostas 202 e 90 respostas 409 (k6); logo depois, disponível 0 e R$ 1.000 reservados; no fim, nenhum centavo a mais ou a menos;
- F6: 5 ordens aceitas com o NATS parado, guardadas na outbox; na volta, todas executadas e os serviços reconectados sozinhos;
- F7: `reserved > compensated > reversal_requested > reversed`, com o resultado do estorno igual no Core e no Trading Engine, e a carteira do Analytics de volta ao que era;
- F8: 30 ordens divididas em 10, 10 e 10 entre 3 réplicas, sem execução duplicada;
- venda: a quantidade reservada volta quando a corretora falha; de 20 vendas simultâneas de um décimo da posição, exatamente 10 são aceitas;
- com a corretora parada de vez (conexão recusada), cada falha conta como tentativa; com o S3 parado, a ordem é executada e a nota sobe depois.

**Se um serviço cair:**

| Serviço | Enquanto está fora | Quando volta |
|---|---|---|
| Core | A API não responde. Os eventos (`order.executed`, `order.failed`) ficam guardados no stream | Consome o que ficou guardado. As ordens que venceram são compensadas pelo verificador de prazo; uma execução que chegou nesse meio-tempo é estornada |
| Trading Engine (uma réplica) | A outra réplica segue. A ordem que estava com a réplica morta é reentregue em até 30 s | Volta a dividir a fila |
| Trading Engine (todas) | O Core aceita ordens e os comandos esperam no stream. Passado o prazo, o Core compensa | Para cada comando vencido, pergunta à corretora se houve execução; se não houve, `order.failed`, que o Core ignora |
| Notification | Nenhum efeito na saga. Os eventos esperam no stream | Envia os avisos atrasados, um por evento |
| Analytics | Nenhum efeito na saga. As consultas de leitura ficam fora | Consome os eventos e alcança o Core |
| Corretora | As chamadas falham e são tentadas de novo. Na última, `order.failed` e compensação | As ordens novas voltam a executar |
| NATS | O Core aceita ordens e guarda os comandos na outbox | Os serviços reconectam e a outbox é publicada (F6) |
| Postgres | A API responde 500. Os consumidores seguram a mensagem atual, sem gastar tentativas | Os consumidores processam a mensagem que seguravam (ADR-021) |
| MiniStack (S3 e segredos) | As ordens seguem. As notas esperam. Um serviço que reiniciar agora fica "não pronto" até ler o segredo | As notas sobem; o serviço termina de subir |

**Antes de fechar a fase, saiba responder,** para cada serviço: "se ele cair agora, o que acontece e o que acontece quando ele voltar?" A resposta precisa bater com o que os logs e os bancos mostram.

---

## Fase 5 · Patrimônio e modelo de leitura

**Objetivo:** a parte de gestão de patrimônio funcionando no Core, com o Analytics montando as visões só a partir de eventos.

> **Concluída.** O que mudou em relação ao plano (ADR-024):
> - `balance.updated` leva o estado inteiro da conta, e não a diferença. Toda mudança de saldo o publica, inclusive as da saga das ordens (reserva, execução e compensação);
> - por isso o Analytics **não** consome `order.compensated`: o saldo liberado chega pelo `balance.updated` da mesma transação. Um evento que leva diferença não pode ser ignorado pela versão, e um que chega fora de ordem não pode ser aplicado;
> - toda conta tem saldo em `cash_balance`. O cartão de crédito fica negativo até o limite (`credit_limit`), e o `UPDATE` condicional é o mesmo das ordens;
> - `net_worth_daily` é uma view sobre o fechamento diário de cada conta (`account_balance_daily`) e os negócios. Uma tabela atualizada a cada evento dependeria da ordem de chegada;
> - o dia de um evento é calculado no fuso do usuário (`REPORT_TIMEZONE`);
> - assinatura é só cadastro (ADR-001: lançamento manual). Não há cobrança automática;
> - `seed.sh` cria as contas pela API, e a corretora recebe o saldo por transferência. Mexer no banco direto deixaria o Analytics diferente do Core;
> - o teste de reconstrução é um cenário do `run-all.sh` (`reconstrucao-analytics`), que agora tem dez;
> - os testes de API do Core ficam em `services/core/internal/apitest`, e `libs/go/testenv` deixou de ser `internal` para os serviços poderem usar.

**O que fazer:**
- **Contratos:** `transaction.recorded` e `balance.updated`, ambos com `accountVersion`.
- **Core:** contas (corrente, corretora, FGTS, cartão), transferências entre contas (a transferência para a corretora aumenta o `available`), lançamentos de gastos e receitas, saldos informados (FGTS) e assinaturas. Mais o OpenAPI em `contracts/http/core.openapi.yaml`.
- **Analytics:**
  - `account_view`, `holding_view`, `net_worth_daily` e `spending_monthly`, respeitando `accountVersion`;
  - ~~o consumidor de `order.compensated`~~: não foi feito, de propósito. O saldo liberado chega pelo `balance.updated` (ver a nota acima);
  - endpoints de leitura, acessados pelo proxy do Core em `/api/analytics/*`.

**Critério de pronto:**
- Testes de API para cada endpoint do Core.
- **Teste de ordem:** enviar a versão 3 de um evento antes da versão 2 deixa a visão na versão 3.
- **Teste de reconstrução:** apagar o schema `analytics` e reprocessar o stream `EVT` desde o início gera exatamente as mesmas visões. É a prova de que o modelo de leitura depende só dos eventos, e é o melhor argumento para o bônus de CQRS.
- `run-all.sh` continua passando.

**Onde cada critério é conferido:**

| Critério | Comando | O que roda |
|---|---|---|
| Testes de API do Core | `scripts/test-integration.sh go` | `services/core/internal/apitest`: toda rota, com os casos de sucesso, de pedido inválido e de saldo insuficiente, mais as corridas (20 gastos simultâneos, transferências cruzadas) |
| Teste de ordem | `scripts/test-integration.sh python` | `test_version_3_before_version_2_leaves_the_view_at_version_3`, em `tests/integration/test_accounts_projection.py` |
| Teste de reconstrução | `scripts/falhas/run-all.sh reconstrucao` | `scripts/falhas/reconstrucao-analytics.sh` |
| Core e Analytics iguais | `scripts/smoke.sh` | Cada conta com a mesma versão e o mesmo saldo nos dois lados, e os resumos respondendo pelo Core |

**Verificado:**
- 28 testes de API do Core, entre eles: 20 gastos simultâneos de R$ 100 com R$ 1.000 dão exatamente 10 aceitos e 10 recusados; transferências cruzadas não travam; o cartão vai até o limite e nem um centavo além;
- 44 testes de integração do Analytics: a versão 3 antes da 2 deixa a visão na 3; o fechamento de cada dia é o estado de maior versão do dia; 01:30 em UTC ainda é o dia anterior em Brasília;
- reconstrução: 18 linhas de visões montadas por 32 eventos, apagadas e remontadas idênticas, com os mesmos 32 eventos aplicados uma vez cada;
- `scripts/falhas/run-all.sh` passa nos dez cenários. F1, F5, F6, F7 e a venda agora também conferem que o Analytics termina com a mesma versão e o mesmo saldo do Core em cada conta: é por onde se vê que o saldo de uma compensação chegou ao modelo de leitura;
- `scripts/smoke.sh`: da criação a `executed` em 19 ms, com as duas mensagens a mais por compra; 247 MiB no total;
- com o Analytics parado, `/api/analytics/*` responde 502 e `/api/accounts` segue respondendo.

**Revisada.** O que a revisão mudou:
- **só o pacote `balance` escreve em `cash_balance`.** Antes, cada `UPDATE` precisava lembrar de somar 1 na versão e publicar o evento; um esquecimento não daria erro, só um resumo errado para sempre. Agora mudar o saldo, subir a versão e gravar o evento são uma chamada só, e uma ida a menos ao banco;
- um saldo informado com data futura é recusado: ele viraria o "mais recente" e prenderia o saldo da conta;
- um corpo JSON que não está em UTF-8 é recusado (400). Antes era aceito, e o nome era gravado estragado (aconteceu com o `seed.sh` no Windows);
- o contrato de `transaction.recorded` exige categoria em receita e gasto, e `transferId` nas pontas de uma transferência;
- com o banco fora, os resumos respondem 503 em JSON, e não 500 em texto;
- a conta pode nascer com saldo inicial (`openingBalance`). O `seed.sh` lançava R$ 100.000 de "receita" na conta de demonstração, que apareciam nos gastos por categoria;
- os erros da API (`svc.ErrInvalid`, `svc.ErrNotFound`, `svc.ErrConflict` e `svc.Fail`) passaram para a biblioteca, e as ordens e o patrimônio usam os mesmos;
- `net_worth_daily` é calculada numa passada só. A primeira versão refazia uma busca para cada dia.

**Ficou de fora, de propósito:**
- apagar ou corrigir um lançamento (o conserto é um lançamento contrário);
- cobrança automática de assinatura;
- reconstruir o modelo de leitura como comando do próprio Analytics: com o stream guardando só 7 dias, não é uma operação segura num sistema em uso;
- juntar "Mercado" e "mercado" numa categoria só: a tela vai oferecer a lista de categorias (fase 7).

**Se um serviço cair (o que esta fase acrescenta):**

| Serviço | Enquanto está fora | Quando volta |
|---|---|---|
| Analytics | Contas, lançamentos e ordens seguem no Core. `/api/analytics/*` responde 502 pelo Core. Os eventos esperam no stream | Consome o que ficou guardado. Como `balance.updated` leva o estado inteiro, basta o evento mais novo de cada conta para ela ficar certa |
| Core | Nada é lançado, e os resumos também ficam fora, porque chegam pelo Core | Publica o que ficou na outbox |
| NATS | O Core grava lançamentos e transferências normalmente: as mensagens ficam na outbox. Os resumos ficam parados no último estado | A outbox é publicada e os resumos alcançam o Core |
| Postgres | A API responde 500; os resumos, 503 | Os consumidores do Analytics processam a mensagem que seguravam |

---

## Fase 6 · Collector

**Objetivo:** cotações e taxas chegando por eventos, sem depender da internet por padrão.

> **Concluída.** O que mudou em relação ao plano (ADR-025):
> - o Core **não** consome `market.price.updated`: a ordem é executada ao preço da corretora, e a tela busca a cotação nos resumos do Analytics;
> - o Collector não guarda `price_daily`: cada cotação vira um evento, e o fechamento de cada dia é do Analytics (`price_daily_view`), no fuso do usuário;
> - a corretora simulada ganhou `GET /prices`, com todos os preços numa chamada;
> - todo valor de mercado vem com a data da cotação (`priceAt`, `pricesAt`). Um ativo sem cotação vale o que custou;
> - o critério da fase virou um cenário do `run-all.sh` (`collector-parado`), que agora tem onze;
> - o F3 e a reconstrução do Analytics param o Collector enquanto contam: com cotações chegando o tempo todo, o número mudaria no meio da conferência.

**O que fazer:**
- Contratos `market.price.updated` e `market.rate.updated`.
- O Collector consulta a corretora simulada a cada `PRICE_POLL_SECONDS`, grava em `market.quote_latest` e `price_daily` e publica pela outbox.
- Taxas de CDI e IPCA de dados fixos (`RATES_SOURCE=fixture`) ou do Banco Central (`RATES_SOURCE=bcb`), guardadas em `index_rate`.
- O Analytics usa os preços para calcular o valor de mercado em `holding_view` e `net_worth_daily`.

**Critério de pronto:**
- Com o Collector rodando, o valor da carteira acompanha o preço da corretora simulada.
- **Com o Collector parado,** o resto do sistema continua funcionando, e as visões mostram o último preço com a data dele. Ao voltar, ele retoma sem duplicar eventos.
- `run-all.sh` continua passando.

**Verificado:**
- `scripts/falhas/collector-parado.sh`: com o Collector rodando, o valor da carteira no Analytics é a posição do Core vezes o preço do Collector; parado, uma ordem nova é executada e os resumos respondem com a cotação e a data dela, que não anda; de volta, nenhuma cotação e nenhuma taxa sai duas vezes;
- `scripts/falhas/run-all.sh` passa nos onze cenários. A reconstrução remonta 46 linhas de visões a partir de 58 eventos, agora com cotações e taxas;
- `scripts/smoke.sh`: 15 ms da criação a `executed`, 277 MiB no total (o Collector usa cerca de 10 MiB);
- a API do Banco Central responde no formato esperado (`RATES_SOURCE=bcb`), conferido com uma consulta à série do CDI.

**Revisada.** O que a revisão mudou:
- o que é uma cotação ou uma taxa válida vem do contrato da mensagem: o Collector monta o evento antes de gravar e descarta o item que não valida, sem derrubar os outros. As expressões copiadas à mão saíram;
- uma cotação com data no futuro é descartada: ela viraria a "mais recente" e bloquearia as seguintes;
- `PRICE_SOURCE_NAME` grande demais para o contrato para o serviço na partida, em vez de fazer toda coleta falhar;
- a regra "quantidade vezes a última cotação, e sem cotação o custo" fica numa view (`holding_valued`);
- com a carteira toda vendida, um dia em que só o preço mudou não vira ponto do histórico;
- no Analytics, a linha de log de cada cotação processada sai em DEBUG, para não empurrar as linhas das ordens para fora do log;
- a conferência dos scripts foi separada em duas: o Analytics alcançou o Core (`check_caught_up`) e tem as cotações e as taxas do Collector (`check_market_caught_up`).

**Se o Collector cair:** nada mais para. As ordens são executadas (o Trading Engine fala com a corretora, e não com o Collector), o patrimônio segue, e os resumos mostram a última cotação com a data dela. Ao voltar, ele publica a cotação seguinte e não repete nenhuma. Se a **corretora simulada** cair, o Collector registra a falha e continua tentando a cada coleta.

---

## Fase 7 · Front

**Objetivo:** as telas do protótipo funcionando sobre as APIs reais, servidas pelo binário do Core.

> **Concluída.** O que mudou em relação ao plano (ADR-026):
> - o Core ganhou `GET /api/orders` e `GET /api/assets`, que as telas precisavam e não existiam;
> - as peças visuais são do próprio projeto, no estilo do shadcn/ui, com os controles nativos do navegador;
> - as fontes são as do sistema, e não as do Google que o protótipo usava: o painel não busca nada na internet;
> - TypeScript 5.9, a versão mais nova que o gerador de tipos do OpenAPI aceita;
> - alertas, aprovação de ordens, importação de extratos e o quadro de estado dos serviços, que estavam no protótipo, ficaram de fora;
> - o aviso de "atualizando" compara a `accountVersion` do Core com a que os resumos já aplicaram, em vez de esperar um tempo fixo.

**O que fazer:**
- `web/` com React, Vite, TypeScript, Tailwind e shadcn/ui; React Router e TanStack Query.
- Tipos da API gerados a partir do OpenAPI de `contracts/http/`, para o front não divergir do backend.
- Telas, nesta ordem:
  1. **Ordens:** criar ordem, acompanhar o status até um estado final, histórico;
  2. **Visão geral:** patrimônio, alocação, últimas ordens;
  3. **Carteira**;
  4. **Gastos.**
- O Dockerfile do Core compila `web/` e embute o resultado com `go:embed`.

**Critério de pronto:**
- `docker compose up` e `http://localhost:<porta>` mostram o painel sem nenhum servidor de front separado.
- Criar uma ordem pela tela mostra a transição até `executed`. Com `EXCHANGE_FAILURE_RATE=1`, mostra `compensated`.
- Depois de lançar um gasto, a Visão geral mostra o aviso de "atualizando" e em seguida o valor novo.

**Verificado no navegador,** com o painel servido pelo Core (`http://127.0.0.1:18080`):
- uma compra de R$ 50 pela tela Ordens aparece "em andamento" e, quando a corretora responde, "executada", com quantidade, preço e taxa;
- com `EXCHANGE_FAILURE_RATE=1`, a ordem termina "não executada", com o motivo ("a corretora não respondeu") e o saldo devolvido;
- com o Analytics parado, um gasto lançado na tela Gastos é salvo e aparece na lista (que é do Core); o cabeçalho mostra "atualizando os resumos…" e, 10 segundos depois, "resumos atrasados: o que você lançou está salvo". Religado o Analytics, o aviso some e o total do mês aparece, sem recarregar a página;
- com a corretora mais lenta que o prazo da ordem (F7), a ordem aparece "não executada" quando o prazo vence e, sem recarregar, passa a "desfeita", com o resultado de desfazer a operação (−R$ 0,03) e o saldo igual ao de antes;
- uma ordem pedida numa tela continua acompanhada ao trocar de tela e voltar;
- Carteira e Gastos mostram os dados reais: posições com preço médio, cotação com a data, resultado e peso; contas com o saldo do Core; ativos, dívidas e patrimônio; categorias do mês.

**Verificado por comando:**
- `scripts/check.sh` confere os tipos gerados do OpenAPI, o `tsc`, os 12 testes do front (formatação e contas em centavos) e o build;
- `scripts/test-integration.sh`: os testes de Go (com `GET /api/orders`, `GET /api/assets` e o handler do painel) e 55 de Python;
- `scripts/smoke.sh`: o Core serve o painel e as telas; 17 ms da criação a `executed`, 269 MiB no total;
- `scripts/falhas/run-all.sh` passa nos onze cenários.

**Revisada.** O que a revisão mudou:
- uma ordem "não executada" continua sendo relida, devagar, por alguns minutos: se a corretora executar depois do prazo (F7), a tela mostra "desfazendo" e "desfeita". Antes, ela parava de acompanhar em "não executada";
- o desfecho de uma ordem é percebido em qualquer tela, e não só com a tela Ordens aberta: é ele que faz os resumos alcançarem o saldo novo. A ordem acompanhada continua a mesma ao trocar de tela e voltar;
- o formulário de transferência não envia mais uma conta de destino diferente da que mostra;
- a data das ordens na Visão geral é a do computador do usuário, e não a de UTC;
- os gastos por categoria são relidos mais uma vez um instante depois de os saldos chegarem: eles vêm de outro evento, aplicado por outro consumidor;
- ativos e dívidas vêm do contrato do patrimônio (`/api/analytics/net-worth`), calculados num lugar só. Antes, a Carteira fazia essa conta com dados do Core e podia discordar do patrimônio ao lado;
- os motivos de falha de uma ordem viraram uma lista fechada no OpenAPI, e o front tem um texto para cada um;
- um arquivo de `assets/` que não existe responde 404, e não o `index.html`;
- todas as telas dividem uma consulta só de ordens, em vez de três;
- as cores do tema claro e do escuro ficaram num lugar só (`light-dark()`), e as larguras em que o layout muda viraram nomes do tema.

**Ficou de fora, de propósito:** testes automáticos das telas (só há os das funções de formatação e do handler que serve o painel); um componente único para os seletores de conta.

**Se um serviço cair, na tela:**

| Serviço | O que o usuário vê |
|---|---|
| Analytics | As telas avisam que os resumos não respondem. Contas, lançamentos e ordens seguem. Quando ele volta, os resumos reaparecem sozinhos |
| Collector | Os valores continuam, com a data da última cotação no cabeçalho, que deixa de andar |
| Trading Engine ou corretora | A ordem fica "em andamento" e termina "não executada" quando o prazo vence ou as tentativas acabam |
| Core | O painel não abre: é ele quem serve as telas e a API |

---

## Depois da fase 7 · Dólar e novo visual

**Pedido:** valores de cripto em dólar, com reais menor; a cotação do dólar à vista; o visual parecido com o do Wealthfolio (ADR-027).

**O que mudou:**
- a corretora simulada cota o dólar (`USD`, não negociável), e o Collector o publica como uma cotação qualquer;
- o Analytics converte para dólar no banco (migração 0005), e a API de leitura devolve os valores em dólar e a cotação usada;
- o painel ganhou barra lateral só de ícones (navegação embaixo no celular), o valor principal grande com os centavos apagados, abas Patrimônio e Investimentos, gráfico de área com períodos de 1M a Tudo, contas agrupadas por tipo, lista de ativos com o selo de cada um e a cotação do dólar no topo;
- um olho esconde todos os valores.

**Verificado:**
- no navegador, claro e escuro, no computador e no celular (375 px, sem rolagem lateral): BTC em US$ com R$ embaixo na Visão geral, na Carteira e na cotação da tela de Ordens; o olho borra todos os valores e eles voltam ao passar o mouse;
- `scripts/check.sh`, `scripts/test-integration.sh` (dois testes novos: os valores em dólar e o histórico com a cotação de cada dia) e `scripts/smoke.sh` (que também confere o valor em dólar);
- `scripts/falhas/run-all.sh`, nos onze cenários.

**Revisado.** O que a revisão mudou:
- o olho passou a esconder todos os valores, inclusive os de Ordens, Gastos e da lista de ordens; o saldo saiu do texto das opções de conta, que um borrão de CSS não alcança;
- uma cotação do dólar zerada (o contrato aceita "0") deixa os valores em dólar vazios, em vez de quebrar a leitura com divisão por zero (teste novo);
- o gráfico de Investimentos em dólar deixa de fora os dias que ainda não tinham cotação do dólar, em vez de misturá-los em reais;
- o ponto do gráfico fica na altura da linha, e o período de 1 mês a partir do dia 31 termina no último dia do mês anterior (teste novo);
- o selo de ordens em andamento é anunciado pelo leitor de tela;
- o valor em dólar e a cotação da carteira vêm da mesma leitura; o topo das duas telas de investimento é um componente só.

---

## Depois da fase 7 · Cotações reais

**Pedido:** as cotações em tempo real, e não simuladas (ADR-028).

**O que mudou:**
- a corretora simulada segue as cotações reais: BTC e ETH em reais na Binance (a cada 5 s) e o dólar comercial na AwesomeAPI (a cada 30 s). APIs públicas, sem chave, e o pedido não leva nenhum dado do usuário;
- a ordem continua sendo executada ao preço que a tela mostra, porque a fonte da tela e da execução é a mesma: a corretora;
- `GET /prices` diz de onde veio cada preço (`source`), e o Collector passa isso adiante no `market.price.updated`;
- sem internet, a corretora segue com a última cotação real, ou com o preço simulado;
- o topo mostra a fonte do dólar (um ponto amarelo quando é simulado), e a tela de Ordens, a fonte da cotação do ativo;
- os cenários de falha e o smoke sobem com `EXCHANGE_PRICE_FEED=simulated`: não dependem da internet nem do mercado.

**Verificado:**
- com o sistema no ar: BTC e ETH com `source: binance`, perto do preço do site da Binance, e o dólar com `source: awesomeapi`, igual ao da AwesomeAPI;
- no navegador: a cotação de Ordens termina em "Binance", o dólar do topo diz "dólar comercial, AwesomeAPI", e o rodapé explica de onde vêm as cotações;
- `scripts/check.sh`, `scripts/test-integration.sh` (teste novo: o Collector guarda de onde veio cada cotação), `scripts/smoke.sh` e `scripts/falhas/run-all.sh`.

**Revisado.** O que a revisão mudou:
- a hora de uma cotação real passou a ser a hora em que a corretora a confirmou. Com a hora da última negociação do dólar (19h42, mercado fechado), a primeira cotação real chegava "mais velha" que a simulada mostrada antes, e o Collector a descartava: o dólar ficava simulado até o mercado abrir.
- `venda-corrida.sh`: a conferência "logo depois da rajada" exigia as 10 vendas ainda reservadas, mas, numa máquina lenta, a rajada levava mais que os 3 s da corretora e uma venda já tinha sido executada. Agora ela confere, numa leitura só, que o reservado mais o já vendido são as 10 vendas.

---

## Depois da fase 7 · Finanças pessoais e o Claude

**Pedido:** integrar as finanças pessoais de um jeito fácil, com dívidas como o financiamento da Caixa, salário e
FGTS para projeções, e conectar o Claude (ADR-029, ADR-030 e ADR-031).

**O que mudou:**
- **Salário** (`/api/salaries`): cadastro com bruto, líquido, dia, carteira assinada e mês das férias; publica `salary.updated` com o estado e a versão.
- **Financiamento** (`/api/loans`): uma conta de dívida (tipo `loan`) cujo saldo é o saldo devedor negativo, mais as condições (SAC ou Price, taxa, encargos) e os saldos devedores informados por data; publica `balance.updated` e `loan.updated`. Só `balance.SetDebt` muda esse saldo.
- **Analytics:** `salary_view` e `loan_view` (maior versão), e `finance.py` com a tabela SAC/Price, a amortização extra e a projeção mês a mês, em `Decimal`. Endpoints `/api/analytics/loans`, `/loans/{id}/schedule`, `/loans/{id}/simulation` e `/projection`.
- **Importação OFX** (`/api/accounts/{id}/imports`): idempotente pelo `FITID`, tudo ou nada, pelo `UPDATE` condicional, com categoria pela descrição e o saldo do banco para comparar.
- **Painel:** tela Planejamento (projeção de 1 a 30 anos, hipóteses editáveis, salários, financiamentos, simulador com dinheiro ou FGTS) e "Importar extrato" na tela Gastos, que converte o windows-1252.
- **MCP** (`services/assistant/cmd/mcp`): servidor stdio com 18 ferramentas sobre a API do Core, iniciado pelo Claude (`.mcp.json`, perfil `mcp` no compose).

**Verificado:**
- testes novos: API do Core (salário, financiamento, saldo devedor, importação OFX SGML e XML, idempotência, tudo ou nada), `finance.py` sem banco (SAC, Price, amortização extra, projeção com 13º, férias, FGTS e CDI), projeções e endpoints do Analytics contra o Postgres, e o MCP com um Core falso;
- o MCP de verdade, pelo stdio dentro do Docker, falando com o Core no ar;
- no navegador, numa cópia separada do sistema: salário e financiamento cadastrados pela tela, a projeção e a próxima parcela atualizadas, a simulação com o FGTS (R$ 20 mil: R$ 39 mil de juros e 24 parcelas a menos), a importação de um OFX em windows-1252 com acentos e categorias certos, e a segunda importação sem duplicar; celular (375 px, sem rolagem lateral) e tema escuro;
- `scripts/check.sh`, `scripts/test-integration.sh`, `scripts/smoke.sh` e `scripts/falhas/run-all.sh`.

**Revisado.** O que a revisão mudou:
- a parcela que vence ainda neste mês saía da dívida na projeção, mas não do dinheiro em conta: agora sai dos dois, no primeiro mês (teste novo);
- a alteração de um salário exige o `fgts`, e a ferramenta do Claude completa com o salário atual o que não veio (FGTS, férias, conta), em vez de mandar vazio;
- um `FITID` repetido no arquivo (alguns bancos reusam) não descarta mais a segunda transação como já importada; `&amp;` do OFX em XML vira `&`;
- alterar as condições e informar o saldo devedor ao mesmo tempo não dá mais deadlock: os dois travam a conta primeiro;
- um financiamento cuja tabela não fecha aparece com o erro, sem derrubar a lista e a projeção; o SAC amortiza pelo menos um centavo;
- a "próxima parcela" e os juros que faltam contam só o que vence de hoje em diante;
- o formulário do demonstrativo propõe a parcela seguinte junto com uma parcela a menos;
- o terço de férias só entra com carteira assinada, como o 13º;
- criar um financiamento com o id de outra conta responde 409, e não 404.

---

## Depois da fase 7 · Chat com o Claude pela assinatura

**Pedido:** conectar a própria assinatura do Claude, como o OpenBot, e um chat para passar as coisas e ele integrar
sozinho salário, FGTS e dívidas (ADR-032).

**O que mudou:**
- serviço `assistant` (Go, no módulo `services/assistant`, junto do MCP): cada mensagem roda o Claude Code 2.1.326 com o token do `claude setup-token`, guardado no Secrets Manager (`pwm/claude`);
- o Claude Code roda só com a leitura dos anexos e as ferramentas da carteira; no chat, as que gravam viram propostas, e só o "Confirmar e gravar" do painel chama o Core;
- o Core repassa `/api/assistant/*` (pacote `upstream`, que também serve o Analytics);
- tela Claude, com o anel de conexão na barra lateral, anexos, modelo e esforço.

**Verificado:**
- testes do chat com um Claude Code falso: o token testado antes de guardar, o anexo na pasta da conversa, a proposta, a confirmação que grava no Core uma vez só, a recusa que não grava, a sessão retomada e a decisão contada ao Claude; o MCP em modo de proposta não chama o Core;
- o Claude Code de verdade na imagem (`claude --version`);
- no navegador, numa cópia separada com o Claude Code falso: token errado recusado, conexão, holerite em PDF virando proposta, confirmação gravando o salário no Core e na projeção, a decisão chegando ao Claude, o anel verde, celular e tema escuro;
- a conversa com a assinatura de verdade depende do token da pessoa e não foi feita aqui.

---

## Depois da fase 7 · Telas sem formulários, tudo pelo Claude

**Pedido:** remover os formulários (tudo pelo Claude), telas mais interativas e visuais, e uma Visão geral melhor (ADR-033).

**O que mudou:**
- o Claude ganhou `create_account`, `transfer`, `create_subscription`, `cancel_subscription`, `place_order`, `list_subscriptions` e `list_orders`;
- o chat abre ao lado de qualquer tela, com pedidos prontos em cada uma;
- gráficos novos (rosca, barras de receitas e gastos), controles deslizantes, cartões de conta e cotações ao vivo;
- `GET /api/analytics/spending/history` no Analytics.

**Verificado:**
- testes novos: o histórico mensal com meses vazios, e as 25 ferramentas do MCP;
- no navegador, numa cópia separada com o Claude Code falso: o pedido pronto abrindo o chat com a frase, a compra de BTC proposta, confirmada e executada pela saga com a ordem acompanhada na tela; o filtro por categoria e a troca de mês nos Gastos; o controle da simulação recalculando na hora; todas as telas no celular sem rolagem lateral;
- `scripts/check.sh`, `scripts/test-integration.sh`, `scripts/smoke.sh` e `scripts/falhas/run-all.sh`.

---

## Depois da fase 7 · Perfis de pessoa

**Pedido:** uma opção no pé da barra lateral para trocar de conta, isto é, de pessoa, com as finanças de cada uma separadas (ADR-036).

**Entregue:**
- Core: tabela `profile` (com o Principal de id fixo), `profile_id` na conta e no salário, o cabeçalho `X-Profile-Id` nas listas e nos cadastros, `GET`/`POST /api/profiles` e a mudança de perfil de uma conta ou de um salário; transferência só dentro do perfil; o `balance.updated` e o `salary.updated` levam o `profileId`;
- Analytics: migração 0009, com cada resumo filtrado pelas contas do perfil e o histórico do patrimônio e a carteira hora a hora como funções do perfil; `scripts/remontar-analytics.sh` para remontar o modelo depois da migração;
- Claude: a conversa fica no perfil em que foi aberta, o MCP recebe `PROFILE_ID`, e a ferramenta `create_profile` (proposta, como todo cadastro);
- painel: o avatar com as iniciais no pé da barra lateral (no celular, no topo), a lista dos perfis e o "Novo perfil, pelo Claude"; uma conversa do chat por perfil;
- a usuária de exemplo no perfil "Ana Paula (exemplo)", separada das contas de demonstração.

**Verificado:**
- testes novos: `apitest/profiles_test.go`, `test_profiles.py` e o chat gravando no perfil da conversa;
- no sistema principal: a migração, a remontagem do Analytics pelo stream e a Ana passando para o perfil dela; no navegador, a troca de perfil pela barra lateral, cada tela só com os dados do perfil e o pedido de perfil novo abrindo o chat;
- `scripts/check.sh`, `scripts/test-integration.sh`, `scripts/smoke.sh` e `scripts/falhas/run-all.sh`.

**Revisado:** `/code-review` achou a conta do salário podendo ser de outro perfil, a conversa de antes dos perfis voltando depois de "Nova conversa", um log antes do commit e uma função repetida nas rotas dos perfis; corrigidos. O cenário de reconstrução pegou as funções do histórico resolvendo os nomes das tabelas no `search_path` de quem chama (a view resolvia na criação); elas fixam o `search_path` do Analytics. Ficaram como limites conhecidos: trocar de perfil numa janela sem armazenamento não faz nada, e um negócio que chega antes da conta fica um instante fora dos resumos.

---

## Depois da fase 7 · Estratégia DCA

**Pedido:** um algoritmo de DCA só para teste, com a rentabilidade dos últimos anos, por ativo e com backtest, e alertas e ordens a partir dele (ADR-037).

**Entregue:**
- corretora simulada: `GET /history/{symbol}`, os fechamentos diários da Binance desde 2020 (ou simulados, determinísticos);
- Collector: o histórico em `market.price_daily` e o evento `market.history.updated`, com o histórico inteiro, quando um dia fecha;
- Analytics: o algoritmo em `strategy.py`, o backtest (`/strategy/backtest`), os sinais com o acerto (`/strategy/signals`) e a migração 0010;
- Core: os planos DCA, o verificador do calendário, o sinal (e o evento `strategy.signal.raised`); no modo compra, o sinal fica pendente, e só a aprovação da pessoa cria a ordem pela saga, na mesma transação da decisão (`strategy.signal.decided`);
- Notification: o aviso de cada sinal; Claude: `backtest_dca`, `list_dca_plans`, `list_dca_signals` e, como proposta, `create_dca_plan`, `run_dca_plan` e `cancel_dca_plan`;
- painel: a tela Estratégia, com as compras esperando aprovação (Aprovar e Dispensar) e o selo no menu.

**Verificado:**
- testes novos: o algoritmo, a projeção e os endpoints do Analytics, o calendário e o verificador do Core, as rotas, o histórico da corretora e do Collector, e o aviso;
- no sistema principal, com o histórico real da Binance: o backtest de BTC e ETH na tela, com a troca de ativo, frequência e período;
- `smoke.sh` com um plano de ponta a ponta (compra pendente sem ordem, aprovação, ordem executada, aprovar de novo com 409, avisos e Analytics), e a reconstrução do Analytics comparando também o histórico, os sinais e as decisões;
- a pedido do usuário, a compra deixou de sair sozinha: ela espera a aprovação;
- `scripts/check.sh`, `scripts/test-integration.sh`, `scripts/smoke.sh` e `scripts/falhas/run-all.sh`.

---

## Fase 8 · Observabilidade e bônus

**Objetivo:** fechar os bônus sobre um sistema que já funciona.

| Bônus | O que fazer | Validação |
|---|---|---|
| Tracing | Jaeger num perfil do Compose; os spans já existem desde a fase 2 | Uma ordem aparece como um único trace atravessando Core, NATS, Trading, corretora simulada, Analytics e Notification |
| Infraestrutura do zero | Garantir que todo recurso vem do Terraform e dos scripts de inicialização | Numa máquina limpa, `git clone` e `docker compose up` deixam tudo pronto, seguindo só o README |
| Versionamento de eventos | `order.executed` v2, com o campo de taxa, publicado ao lado da v1 | Um consumidor novo lê a v2, e os consumidores antigos continuam funcionando com a v1, com `run-all.sh` passando |
| CQRS | Já entregue na fase 5 | O teste de reconstrução da fase 5 |

**Critério de pronto:** cada bônus com sua validação passando, e `run-all.sh` verde.

**Entregue (ADR-038):**
- **Tracing:** o Jaeger 2.23.0 no perfil `tracing`, o Analytics (Python) entrando no trace, e `scripts/tracing.sh`, que faz uma ordem e confere pela API do Jaeger um único trace atravessando Core, Trading Engine, corretora simulada, Analytics e Notification.
- **Versionamento:** `order.executed` v2 (a v1 mais `currency` e `total`), publicado pelo Trading Engine ao lado da v1, na mesma transação, num assunto próprio (`evt.order.executed.v2`). O Notification é o consumidor novo e lê a v2; Core, Analytics e a nota de corretagem continuam na v1.
- **Infraestrutura do zero:** conferida numa cópia limpa do projeto, só com os arquivos que vão para o Git, seguindo só o README.
- **CQRS:** a reconstrução do Analytics, no `run-all.sh`.

---

## Definição de pronto de qualquer fase

- [ ] O critério de pronto da fase passa por comando, não por inspeção visual.
- [ ] `scripts/falhas/run-all.sh` continua passando (a partir da fase 4).
- [ ] Contratos alterados foram regenerados, e nenhum tipo gerado foi editado à mão.
- [ ] Logs novos têm `correlationId`; health checks novos respondem.
- [ ] `/code-review` e `/simplify` rodaram sem remover mecanismos de confiabilidade.
- [ ] O README explica como rodar o que a fase entregou.
