# RabbitMQ, eventos, Subscriptions e webhook

Este documento explica a comunicação assíncrona do sistema: como o RabbitMQ está configurado, quais eventos existem e quem os produz e consome, como as mensagens são assinadas, e como os eventos chegam ao navegador (GraphQL Subscriptions via WebSocket) e ao MS Pagamento (webhook REST). Documentos relacionados:

- [`backend.md`](backend.md): cada microsserviço, os bancos e a infraestrutura.
- [`frontend.md`](frontend.md): como o Angular consome as Subscriptions e exibe os toasts.

## 1. Visão geral

Os microsserviços não chamam uns aos outros para executar o fluxo do pedido ou o disparo de promoções. Em vez disso, cada um **publica eventos** ("o pedido foi criado", "o pagamento foi aprovado", "uma promoção foi gerada") e **reage** aos eventos que lhe interessam. O RabbitMQ é o intermediário.

Conceitos usados aqui:

| Termo | Significado neste projeto |
|---|---|
| **Exchange** | Ponto de entrada das mensagens. Os eventos principais vão para a exchange `eCommerce`. |
| **Routing key** | O "assunto" da mensagem, como `pedido.criado` ou `promocao.gerada`. A exchange usa isso para decidir o destino. |
| **Fila** | Onde as mensagens esperam. Cada microsserviço tem a sua. |
| **Binding** | Regra "esta fila recebe esta routing key". |

## 2. Topologia

Criada por `go run ./setup/main` (arquivo `setup/rabbitmq.go`).

**Exchange `eCommerce`:** tipo `direct`, durável. Uma mensagem vai para as filas cujo binding tem **exatamente** a routing key da mensagem.

| Fila | Routing keys recebidas |
|---|---|
| `estoque` | `pedido.criado`, `pedido.excluido` |
| `principal` | `pedido.estoque_ok`, `estoque.indisponivel`, `pagamento.criado`, `pagamento.aprovado`, `pagamento.recusado`, `pedido.enviado`, `promocao.gerada` |
| `pagamento` | `pedido.estoque_ok` |
| `entrega` | `pagamento.aprovado` |
| `promocoes` | `interesse.promocao` |

Todas as filas são duráveis. Algumas routing keys aparecem em mais de uma fila (`pedido.estoque_ok` vai para `principal` e `pagamento`; `pagamento.aprovado` vai para `principal` e `entrega`). Isso é intencional: a mesma mensagem é **copiada para as duas filas**, e cada consumidor processa a sua cópia.

**Exchange `Promoções`:** tipo `topic`, com as filas `Q1` (routing keys `promocao.categoria.A` e `promocao.categoria.B`) e `Q2` (`promocao.categoria.*`). O MS Promoções continua publicando `promocao.categoria.<A|B|C>` nessa exchange por compatibilidade, além de publicar `promocao.gerada` na exchange `eCommerce` para entrega via GraphQL Subscription pelo MS Principal.

```mermaid
flowchart LR
    PR["Principal"]
    ES["Estoque"]
    PG["Pagamento"]
    EN["Entrega"]
    PM["Promocoes"]
    X{{"exchange eCommerce (direct)"}}
    Qe["fila estoque"]
    Qp["fila principal"]
    Qg["fila pagamento"]
    Qn["fila entrega"]
    Qm["fila promocoes"]

    PR -- "pedido.criado, pedido.excluido, interesse.promocao" --> X
    ES -- "pedido.estoque_ok, estoque.indisponivel" --> X
    PG -- "pagamento.criado, aprovado, recusado" --> X
    EN -- "pedido.enviado" --> X
    PM -- "promocao.gerada" --> X
    X --> Qe --> ES
    X --> Qp --> PR
    X --> Qg --> PG
    X --> Qn --> EN
    X --> Qm --> PM
```

## 3. Catálogo de eventos

Todos os eventos viajam dentro do envelope assinado descrito na seção 5. A coluna "Payload" mostra o conteúdo do campo `payload`.

| Routing key | Publicado por | Consumido por | Payload | O que acontece |
|---|---|---|---|---|
| `pedido.criado` | Principal | Estoque | `{ "pedido_id": 1, "itens": [ { "produto_id": 1, "quantidade": 2 } ] }` | Estoque verifica e reserva |
| `pedido.excluido` | Principal | Estoque | `{ "pedido_id": 1 }` | Estoque devolve a reserva e apaga o pedido local |
| `pedido.estoque_ok` | Estoque | Principal, Pagamento | `{ "pedido_id": 1 }` | Principal: `ESTOQUE_DISPONIVEL` + Subscription. Pagamento: cria a cobrança |
| `estoque.indisponivel` | Estoque | Principal | `{ "pedido_id": 1 }` | Principal: `ESTOQUE_INDISPONIVEL` + Subscription e publica `pedido.excluido` |
| `pagamento.criado` | Pagamento | Principal | `{ "pedido_id": 1, "url_checkout": "http://..." }` | Principal repassa via Subscription `pedidoAtualizado` (a situação não muda) |
| `pagamento.aprovado` | Pagamento | Principal, Entrega | `{ "pedido_id": 1 }` | Principal: `PAGAMENTO_APROVADO` + Subscription. Entrega: prepara o envio |
| `pagamento.recusado` | Pagamento | Principal | `{ "pedido_id": 1 }` | Principal: `PAGAMENTO_RECUSADO` + Subscription e publica `pedido.excluido` |
| `pedido.enviado` | Entrega | Principal | `{ "pedido_id": 1, "nota_id": "..." }` | Principal: `ENVIADO` + Subscription |
| `interesse.promocao` | Principal | Promoções | `{ "email": "a@b.com", "categorias": ["A","C"], "acao": "CADASTRAR" }` | Promoções grava ou apaga o interesse (`CADASTRAR` ou `CANCELAR`) |
| `promocao.gerada` | Promoções | Principal | `{ "categoria": "A", "produto": "...", "desconto": 25, "mensagem": "..." }` | Principal filtra por categoria e repassa via Subscription `promocaoGerada` |

O `pedido.excluido` é publicado pelo Principal em **três** situações: quando o usuário exclui o pedido, quando o estoque é indisponível e quando o pagamento é recusado. Nos dois últimos casos, o pedido continua no banco do Principal (só muda a situação).

## 4. Fluxos completos

### 4.1 Caminho feliz (pedido)

```mermaid
sequenceDiagram
    participant FE as Frontend
    participant PR as Principal
    participant ES as Estoque
    participant PG as Pagamento
    participant MK as Mock
    participant EN as Entrega

    FE->>PR: GraphQL mutation criarPedido
    PR->>PR: grava pedido CRIADO
    PR-->>FE: criarPedido = true
    PR->>ES: pedido.criado
    ES->>ES: reserva produtos
    ES->>PR: pedido.estoque_ok
    ES->>PG: pedido.estoque_ok
    PR-->>FE: WS Subscription pedidoAtualizado (pedido.estoque_ok)
    PG->>MK: POST /cobrancas
    MK-->>PG: checkout_url
    PG->>PR: pagamento.criado
    PR-->>FE: WS Subscription pedidoAtualizado (pagamento.criado + urlCheckout)
    FE->>MK: usuário aprova em /checkout
    MK->>PG: webhook APROVADO
    PG->>PR: pagamento.aprovado
    PG->>EN: pagamento.aprovado
    PR-->>FE: WS Subscription pedidoAtualizado (pagamento.aprovado)
    EN->>PR: pedido.enviado
    PR-->>FE: WS Subscription pedidoAtualizado (pedido.enviado)
```

### 4.2 Estoque indisponível

```mermaid
sequenceDiagram
    participant PR as Principal
    participant ES as Estoque
    participant FE as Frontend

    PR->>ES: pedido.criado
    ES->>ES: saldo insuficiente (ou erro): rollback
    ES->>PR: estoque.indisponivel
    PR->>PR: situacao ESTOQUE_INDISPONIVEL
    PR-->>FE: WS Subscription pedidoAtualizado (estoque.indisponivel)
    PR->>ES: pedido.excluido
    ES->>ES: nada a devolver
```

### 4.3 Pagamento recusado

```mermaid
sequenceDiagram
    participant MK as Mock
    participant PG as Pagamento
    participant PR as Principal
    participant ES as Estoque
    participant FE as Frontend

    MK->>PG: webhook RECUSADO
    PG->>PR: pagamento.recusado
    PR->>PR: situacao PAGAMENTO_RECUSADO
    PR-->>FE: WS Subscription pedidoAtualizado (pagamento.recusado)
    PR->>ES: pedido.excluido
    ES->>ES: devolve a reserva e apaga o pedido local
```

O mesmo caminho acontece se o provedor de pagamento estiver fora do ar quando o MS Pagamento tenta criar a cobrança: o serviço publica `pagamento.recusado` por conta própria.

### 4.4 Promoções em tempo real

```mermaid
sequenceDiagram
    participant FE as Frontend
    participant PR as Principal
    participant PM as Promoções

    FE->>PR: GraphQL mutation registrarInteresse (email, categorias)
    PR->>PM: interesse.promocao (CADASTRAR)
    PM->>PM: persiste interesse em db_promocoes
    FE-->>PR: WS Subscription promocaoGerada(categorias)
    loop A cada 5s a 20s
        PM->>PM: sorteia categoria, produto e desconto
        PM->>PR: promocao.gerada
        PR->>PR: filtra assinantes pela categoria
        PR-->>FE: WS Subscription promocaoGerada (apenas se categoria bate)
    end
    FE->>PR: GraphQL mutation cancelarInteresse (email)
    PR->>PM: interesse.promocao (CANCELAR)
    PM->>PM: remove interesse de db_promocoes
```

## 5. Segurança das mensagens (assinatura)

O pacote `seguranca` garante que uma mensagem foi realmente produzida por quem diz ter produzido, e que não foi alterada no caminho.

### Envelope

Toda mensagem publicada tem este formato no corpo AMQP:

```json
{
  "payload":   { "pedido_id": 1 },
  "producer":  "estoque",
  "signature": "<assinatura em base64>"
}
```

### Como é criada (`CriarPacote`)

1. Serializa o payload em JSON.
2. Monta o texto `producer + ":" + payload` e calcula o **SHA-256**.
3. Assina o hash com a **chave privada Ed25519** do serviço.
4. Devolve o envelope com o payload, o nome do produtor e a assinatura.

### Como é verificada (`AbrirPacote`)

1. Lê o envelope e procura a chave pública do `producer` no mapa de chaves carregado na inicialização. Se não existe, descarta.
2. Recalcula o hash do mesmo jeito e verifica a assinatura. Se for inválida, **descarta a mensagem** (o consumidor registra o erro e segue para a próxima).
3. Só então entrega o `payload` para o código de negócio.

### Chaves

Geradas por `GerarChaves()` (chamada pelo setup), uma vez por execução do `make setup`/`make dev`:

- Cada serviço (`principal`, `estoque`, `pagamento`, `entrega`, `promocoes`) recebe um par Ed25519 em `ms-<nome>/.chaves/`: `<nome>_private.pem` (permissão `0600`) e `<nome>_public.pem`.
- A chave **pública** de cada serviço é copiada para a pasta `.chaves/` de todos os outros. A chave privada **nunca** sai da pasta do dono.
- A chave pública do Promoções também é copiada para `consumidor/.chaves/`.
- Cada serviço carrega suas chaves de `ms-<nome>/.chaves/` ao iniciar: a própria privada (para assinar) e todas as públicas (para verificar).

> Como as chaves são **regeneradas a cada setup**, todos os serviços precisam ser iniciados depois dele. Se um serviço antigo continuar rodando com chaves antigas, as mensagens dele serão descartadas com "assinatura inválida".

### O que a assinatura garante e o que não garante

| Garante | Não garante |
|---|---|
| **Autenticidade:** quem assinou tem a chave privada do produtor | **Confidencialidade:** o payload viaja em texto, apenas assinado |
| **Integridade:** o payload não foi alterado | **Proteção contra repetição:** não há *timestamp* nem *nonce*; uma mensagem válida capturada pode ser reenviada |
| | **Autorização por tipo de evento:** qualquer serviço com chave válida poderia publicar qualquer routing key |

## 6. Webhook de pagamento

O webhook é a forma de o provedor de pagamento avisar o MS Pagamento do resultado, **de forma assíncrona**: o provedor chama o sistema quando o usuário decide, em vez de o sistema ficar perguntando.

**Endpoint:** `POST http://localhost:8083/webhook/pagamento`

```json
{ "pedido_id": 1, "status": "APROVADO" }
```

`status` aceita `APROVADO` ou `RECUSADO`.

**Resposta:**

| Código | Quando |
|---|---|
| `200` | Resultado aceito e evento publicado (`{ "mensagem": "ok" }`) |
| `400` | JSON inválido, campo ausente ou status diferente de `APROVADO`/`RECUSADO` |
| `404` | O pedido não tem cobrança pendente (já respondida, inexistente ou serviço reiniciado) |
| `500` | Falha ao publicar no RabbitMQ. O pedido volta a ficar pendente para permitir nova tentativa |

**Como funciona por dentro:**

1. Ao criar a cobrança, o serviço registra o pedido em um mapa de **pendentes** (em memória).
2. Quando o webhook chega, ele remove o pedido dos pendentes (isso impede processar a mesma resposta duas vezes) e publica `pagamento.aprovado` ou `pagamento.recusado`.

**No projeto:** o "provedor" é o mock em Go (`:8082`). A página Angular chama o mock, e o mock chama o webhook com o `webhook_url` que recebeu na criação da cobrança.

**Limitação importante:** o webhook **não autentica o chamador**. Qualquer cliente que conheça o endereço pode aprovar um pagamento pendente. Provedores reais assinam as chamadas de webhook e o receptor verifica a assinatura. Aqui isso foi deixado de fora por ser um mock.

## 7. GraphQL Subscriptions (WebSocket)

As notificações em tempo real (antes feitas por um canal SSE avulso) foram substituídas por **GraphQL Subscriptions** usando WebSockets (`graphql-ws`) no mesmo endpoint da API.

**Endpoint:** `ws://localhost:8080/api/graphql`

### Lado do servidor (hubs do MS Principal)

O MS Principal mantém dois hubs em memória para distribuir eventos recebidos do RabbitMQ:

1. **Hub de Pedidos (`pedidos_hub.go` — Subscription `pedidoAtualizado`):**
   - Cada assinatura aberta recebe um canal próprio (buffer de 20 eventos).
   - Quando um evento de pedido chega do RabbitMQ, o `broadcast()` entrega o evento a todos os assinantes conectados sem bloquear (se o buffer de um cliente lento encher, o evento é descartado só para ele).
   - Se não há clientes conectados, o evento é descartado (`[PEDIDOS-HUB] Nenhum cliente conectado...`).
   - Quando o cliente encerra o WebSocket ou cancela a subscription, o canal é removido do hub.

2. **Hub de Promoções (Subscription `promocaoGerada(categorias)`):**
   - Cada assinatura registra um canal e a lista de categorias de interesse normalizadas (`A`, `B`, `C`).
   - Ao consumir `promocao.gerada` da fila `principal`, o hub verifica as categorias de cada assinante e envia a promoção **apenas para quem tem interesse naquela categoria**.

### Payloads das Subscriptions

**`pedidoAtualizado`:** `{ tipo, pedidoId, situacao, urlCheckout? }`

| `tipo` | `situacao` enviada | Observação |
|---|---|---|
| `pedido.estoque_ok` | `ESTOQUE_DISPONIVEL` | |
| `estoque.indisponivel` | `ESTOQUE_INDISPONIVEL` | |
| `pagamento.criado` | `ESTOQUE_DISPONIVEL` | Leva `urlCheckout` |
| `pagamento.aprovado` | `PAGAMENTO_APROVADO` | |
| `pagamento.recusado` | `PAGAMENTO_RECUSADO` | |
| `pedido.enviado` | `ENVIADO` | |

**`promocaoGerada`:** `{ categoria, produto, desconto, mensagem }`

### Limitações das Subscriptions neste projeto

- **Sem histórico:** eventos enviados enquanto ninguém está conectado são perdidos. O frontend compensa sincronizando os pedidos via query GraphQL `pedidos`.
- **Sem filtro por usuário em `pedidoAtualizado`:** todos os clientes conectados recebem os eventos de todos os pedidos (o sistema não tem autenticação/login). Já `promocaoGerada` filtra por categoria informada na subscription.
- **Conexões longas atrapalham o desligamento:** ao encerrar o Principal, o *shutdown* pode estourar o tempo de 5 s (`context deadline exceeded`) se houver WebSockets abertos. É inofensivo.

## 8. Como publicar e consumir (padrões do código)

- **Dois canais por serviço:** um só para publicar, outro só para consumir.
- **Publicação concorrente:** no Principal e no Pagamento, vários trechos podem publicar ao mesmo tempo (resolvers/handlers e consumidor). Como o canal AMQP não é seguro para isso, usa-se um `Mutex` em volta de cada publicação. No Estoque e na Entrega, só a goroutine do consumidor publica, então não há mutex.
- **`auto-ack = true`:** a mensagem é considerada entregue assim que sai da fila, antes de ser processada.
- **Consumidor exclusivo** nas filas `principal` e `estoque` (`exclusive = true`): só uma instância de cada pode consumir, então esses serviços não escalam horizontalmente sem mudar isso.
- **Descarte seguro:** mensagem com assinatura inválida, produtor desconhecido ou JSON incorreto é registrada no log e ignorada, sem derrubar o serviço.

### Garantias de entrega (e o que falta)

O desenho oferece, no máximo, **"no máximo uma vez"** (*at most once*):

- Com `auto-ack`, se o serviço cair no meio do processamento, a mensagem se perde.
- As mensagens não são marcadas como persistentes (as filas são duráveis, mas as mensagens, não); um reinício do RabbitMQ pode apagar mensagens que estavam na fila.
- Publicações usam `mandatory = false`: se nenhuma fila estiver ligada à routing key, a mensagem é descartada em silêncio.
- Não há reenvio automático nem fila de mensagens mortas (*dead letter*).

Para o contexto do projeto isso é aceitável. Em produção, o caminho seria *ack* manual, mensagens persistentes, *dead letter* e idempotência nos consumidores (o Estoque já trata `pedido.criado` duplicado).

## 9. Depuração

**Painel do RabbitMQ:** `http://localhost:15672` (usuário e senha de acordo com o `.env`; o código usa `guest`). Em *Queues* dá para ver as filas, quantas mensagens estão prontas e quantos consumidores estão ligados.

**Inspecionar Subscriptions em tempo real:** abra o DevTools do navegador → aba **Network** → filtro **WS** → clique na conexão `graphql` (`ws://localhost:8080/api/graphql`) e acompanhe os frames na aba **Messages**.

**Prefixos dos logs:** `[INFO-MS-<SERVIÇO>]`, `[ERRO-MS-<SERVIÇO>]`, `[PEDIDOS-HUB]` e `[PROMOCOES-HUB]`.

Sintomas comuns:

| Sintoma no log | Causa provável |
|---|---|
| `assinatura inválida` ou `chave pública desconhecida` | Chaves regeneradas com serviços antigos ainda rodando. Reinicie tudo depois do setup. |
| `Falha ao processar pedido N: ... relation "pedidos" does not exist` | O `schema.sql` do estoque não foi aplicado |
| `mock indisponível ... connection refused` na porta 8082 | O mock de pagamento não está rodando |
| `[PEDIDOS-HUB] Nenhum cliente conectado. Evento ... descartado` | Nenhum navegador estava conectado à Subscription `pedidoAtualizado` |
| `Falha ao conectar no RabbitMQ` | Container parado, ou usuário e senha diferentes de `guest` |
| Pedido parado em `CRIADO` | `pedido.criado` não foi publicado ou o Estoque não está rodando |
| Pedido parado em `ESTOQUE_DISPONIVEL` | Aguardando pagamento (use o link do toast ou o botão "Pagar") ou o MS Pagamento está fora |