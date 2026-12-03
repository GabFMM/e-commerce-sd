# Guia de Apresentação — API GraphQL & WebSockets

Guia focado na arquitetura **GraphQL** do e-commerce (Backend em Go com `gqlgen` + Frontend em Angular), cobrindo onde a API está exposta, o contrato, os models, a seleção de campos, o fluxo completo de WebSocket/Subscriptions e as perguntas mais prováveis na avaliação.

---

## 1. Onde o GraphQL está exposto na arquitetura

O projeto expõe **dois servidores GraphQL** com papéis distintos:

| Serviço | Endereço | Protocolos | Papel |
|---|---|---|---|
| **MS Principal** (`ms-principal`) | `http://localhost:8080/api/graphql` e `ws://localhost:8080/api/graphql` | HTTP `POST` + WebSocket (`graphql-ws`) | **API Gateway GraphQL** do frontend. Centraliza todas as Queries, Mutations e Subscriptions em um único endpoint. |
| **MS Estoque** (`ms-estoque`) | `http://127.0.0.1:8081/graphql` | HTTP `POST` | **Serviço GraphQL interno**. Exposto para consultas de catálogo/saldo; o MS Principal consome esse endpoint como cliente GraphQL. |

```mermaid
flowchart LR
    FE["Frontend Angular (:4200)"]
    PR["MS Principal (:8080/api/graphql)<br/>Gateway GraphQL: Query, Mutation, Subscription"]
    ES["MS Estoque (:8081/graphql)<br/>GraphQL Interno: Query produtos"]

    FE -- "HTTP POST (Queries / Mutations)" --> PR
    FE <-- "WebSocket graphql-ws (Subscriptions)" --> PR
    PR -- "HTTP POST (Query produtos)" --> ES
```

> **Por que ainda existe REST no projeto?** Apenas na ponta externa do **Mock de Pagamento** (`:8082` ↔ webhook `:8083`), porque ele simula um gateway externo (como Stripe ou Mercado Pago) fora do domínio interno da aplicação. Toda a comunicação da nossa aplicação (Frontend ↔ Principal e Principal → Estoque) é 100% GraphQL.

---

## 2. O Contrato GraphQL (Schema-First) e os Models

O backend utiliza a abordagem **Schema-First** com o framework **`gqlgen`** (Go): primeiro escrevemos o contrato no arquivo `.graphqls`, e a ferramenta gera automaticamente os **models Go** (`models_gen.go`), o motor de validação de tipos e as interfaces dos resolvers.

### 2.1 Contrato do MS Principal (`ms-principal/graph/schema.graphqls`)

O schema define a "linguagem comum" entre backend e frontend, dividido em quatro blocos: **tipos de saída (`type`)**, **tipos de entrada (`input`)**, **operações de leitura/escrita (`Query`/`Mutation`)** e **operações em tempo real (`Subscription`)**.

```graphql
# === TIPOS DE SAÍDA (MODELS DE RESPOSTA) ===

type Produto {
  id: Int!
  nome: String!
  categoria: String!
  quantidadeDisponivel: Int!
}

type ItemPedido {
  produtoId: Int!
  quantidade: Int!
}

type Pedido {
  id: Int!
  situacao: String!
  produtos: [ItemPedido!]!
}

type EventoPedido {
  tipo: String!
  pedidoId: Int!
  situacao: String!
  urlCheckout: String        # Opcional (sem "!"): só vem preenchido em "pagamento.criado"
}

type Promocao {
  categoria: String!
  produto: String!
  desconto: Int!
  mensagem: String!
}

# === TIPOS DE ENTRADA (INPUTS DAS MUTATIONS) ===

input ItemPedidoInput {
  produtoId: Int!
  quantidade: Int!
}

input CriarPedidoRequest {
  itens: [ItemPedidoInput!]!
}

input RemoverPedidoRequest {
  id: Int!
}

input RegistrarInteresseRequest {
  email: String!
  categorias: [String!]!
}

input CancelarInteresseRequest {
  email: String!
}

# === OPERAÇÕES ===

type Query {
  produtos(ids: [Int!], nomeLike: String): [Produto!]!
  pedidos: [Pedido!]!
}

type Mutation {
  criarPedido(request: CriarPedidoRequest!): Boolean!
  removerPedido(request: RemoverPedidoRequest!): Boolean!
  registrarInteresse(request: RegistrarInteresseRequest!): Boolean!
  cancelarInteresse(request: CancelarInteresseRequest!): Boolean!
}

type Subscription {
  pedidoAtualizado: EventoPedido!
  promocaoGerada(categorias: [String!]!): Promocao!
}
```

### 2.2 Contrato do MS Estoque (`ms-estoque/graph/schema.graphqls`)

O MS Estoque expõe um contrato enxuto, focado apenas no domínio de estoque:

```graphql
type Produto {
  id: Int!
  nome: String!
  categoria: String!
  quantidadeDisponivel: Int!
}

type Query {
  produtos(ids: [Int!], nomeLike: String): [Produto!]!
}
```

### 2.3 Entendendo a Nulabilidade e Tipagem no Contrato

Um ponto que costuma ser cobrado na apresentação é o significado de `!` no schema:

| Expressão no Schema | Significado exato | Exemplo no projeto |
|---|---|---|
| `String!` | Campo obrigatório, nunca pode ser `null`. | `nome: String!` |
| `String` | Campo opcional, pode retornar `null`. | `urlCheckout: String` (só existe quando o evento é `pagamento.criado`) |
| `[Int!]` | A lista em si é opcional (pode omitir o filtro), mas se enviada, nenhum item dentro dela pode ser `null`. | `produtos(ids: [Int!])` |
| `[Produto!]!` | A lista nunca é `null` (no mínimo `[]`) e nenhum elemento dentro dela é `null`. | Retorno de `produtos` e `pedidos` |

### 2.4 Como o Contrato vira Models no Backend (Go) e no Frontend (TypeScript)

**No Backend (`ms-principal/graph/model/models_gen.go`):**
Ao rodar o gerador do `gqlgen`, cada `type` e `input` vira uma `struct` Go fortemente tipada. Campos anuláveis (sem `!`) viram ponteiros (`*string`), enquanto campos obrigatórios (`!`) viram valores diretos (`string`, `int`):

```go
// Gerado automaticamente pelo gqlgen a partir do schema.graphqls
type EventoPedido struct {
    Tipo        string  `json:"tipo"`
    PedidoID    int     `json:"pedidoId"`
    Situacao    string  `json:"situacao"`
    URLCheckout *string `json:"urlCheckout,omitempty"` // ponteiro porque no schema não tem "!"
}

type Promocao struct {
    Categoria string `json:"categoria"`
    Produto   string `json:"produto"`
    Desconto  int    `json:"desconto"`
    Mensagem  string `json:"mensagem"`
}
```

**Por que isso é forte?** Se alguém mudar o `schema.graphqls` (ex.: renomear `quantidadeDisponivel` para `saldo`), o código Go **nem compila** até os resolvers serem atualizados. O contrato nunca fica dessincronizado do código.

**No Frontend (`frontend/src/app/features/services/`):**
Os serviços Angular espelham o contrato com interfaces TypeScript (`ProdutoDTO`, `PedidoResponse`, etc.), garantindo autocomplete e segurança de tipos ao ler a resposta da query:

```typescript
export interface ProdutoDTO {
  id: number;
  nome: string;
  categoria: string;
  quantidadeDisponivel: number;
}

export interface PedidoResponse {
  id: number;
  situacao: string;
  produtos: {
    produtoId: number;
    quantidade: number;
  }[];
}
```

> **Detalhe importante sobre `type` vs `input`:** Em GraphQL não se pode usar o mesmo `type` como argumento de uma Mutation. Tipos de saída (`type`) podem ter campos calculados ou relacionamentos cíclicos; tipos de entrada (`input`) são puramente estruturais (dados brutos enviados pelo cliente). Por isso temos `ItemPedido` (saída) e `ItemPedidoInput` (entrada).

---

## 3. Seleção de Campos na Prática (Fim do Overfetching e Underfetching)

Uma das maiores vantagens do GraphQL sobre REST é que **quem decide o formato da resposta é o cliente, não o servidor**.

### 3.1 Mesmo endpoint, payloads diferentes (sem Overfetching)

Em uma API REST tradicional (`GET /api/produtos`), o servidor sempre devolve o JSON completo do produto. No GraphQL, o cliente pede **somente os campos necessários para aquele componente**:

**Cenário A — Tela do Catálogo** (precisa de tudo para montar os cards e validar estoque):
```graphql
query {
  produtos {
    id
    nome
    categoria
    quantidadeDisponivel
  }
}
```

**Cenário B — Resumo rápido ou validação de nomes por ID** (só precisa de `id` e `nome`, economizando tráfego):
```graphql
query BuscarNomes($ids: [Int!]) {
  produtos(ids: $ids) {
    id
    nome
  }
}
```
Resposta devolvida pelo servidor:
```json
{
  "data": {
    "produtos": [
      { "id": 1, "nome": "Notebook" },
      { "id": 2, "nome": "Mouse" }
    ]
  }
}
```
Os campos `categoria` e `quantidadeDisponivel` nem trafegam na rede.

### 3.2 Combinação de múltiplas queries em uma única requisição (sem Underfetching)

Se uma tela precisasse carregar o catálogo de produtos e a lista de pedidos ao mesmo tempo, no REST seriam 2 requisições HTTP (`GET /produtos` e `GET /pedidos`). No GraphQL, o cliente pode buscar ambos em **uma única chamada `POST /api/graphql`**:

```graphql
query DashboardInicial {
  produtos {
    id
    nome
    quantidadeDisponivel
  }
  pedidos {
    id
    situacao
  }
}
```

### 3.3 Uso de `variables` nas requisições

Em vez de interpolar valores direto na string da query (o que impede cache de parsing e abre brecha para injeção), o frontend envia a query parametrizada junto com um objeto JSON `variables`:

```json
{
  "query": "query ($ids: [Int!], $nomeLike: String) { produtos(ids: $ids, nomeLike: $nomeLike) { id nome categoria quantidadeDisponivel } }",
  "variables": {
    "ids": [1, 2],
    "nomeLike": "Note"
  }
}
```

---

## 4. Backend em Detalhe: Servidor GraphQL, Resolvers e MS → MS

### 4.1 Como o servidor GraphQL é montado no MS Principal (`ms-principal/main.go`)

O `ms-principal` usa `handler.New(...)` do `gqlgen` (em vez de `NewDefaultServer`, ou configurando explicitamente os transportes) para habilitar **HTTP `POST`** e **WebSocket** na mesma rota `/api/graphql`, além de configurar CORS para o Angular (`http://localhost:4200`):

```go
// Estrutura de exposição do endpoint único /api/graphql no ms-principal
srv := handler.New(graph.NewExecutableSchema(graph.Config{
    Resolvers: &graph.Resolver{
        // dependências injetadas: hubs de WS, cliente do estoque, canal de eventos, etc.
    },
}))

// 1. Transporte HTTP para Queries e Mutations
srv.AddTransport(transport.Options{})
srv.AddTransport(transport.POST{})

// 2. Transporte WebSocket para Subscriptions (protocolo graphql-ws)
srv.AddTransport(&transport.Websocket{
    KeepAlivePingInterval: 10 * time.Second,
    Upgrader: websocket.Upgrader{
        CheckOrigin: func(r *http.Request) bool {
            return r.Header.Get("Origin") == "http://localhost:4200"
        },
    },
})

mux.Handle("/api/graphql", corsMiddleware(srv))
```

**O que acontece quando chega uma requisição em `/api/graphql`?**
1. Se for `OPTIONS` → responde o preflight de CORS.
2. Se for `POST` com `Content-Type: application/json` → `transport.POST` faz o parse da query/mutation, valida contra o schema e chama o resolver correspondente.
3. Se for `GET` com headers `Upgrade: websocket` e `Sec-WebSocket-Protocol: graphql-ws` → `transport.Websocket` faz o upgrade da conexão HTTP para WebSocket e passa a gerenciar Subscriptions.

### 4.2 Comunicação GraphQL entre Microsserviços (MS Principal → MS Estoque)

Quando o frontend executa a query `produtos(ids, nomeLike)` no **MS Principal**, o resolver não acessa o banco do estoque. Ele atua como um **cliente GraphQL**, montando uma requisição `POST` para `http://127.0.0.1:8081/graphql` (timeout de 5s):

```go
// Fluxo do resolver Query.Produtos no ms-principal
reqBody := map[string]any{
    "query": `query ($ids: [Int!], $nomeLike: String) {
        produtos(ids: $ids, nomeLike: $nomeLike) {
            id
            nome
            categoria
            quantidadeDisponivel
        }
    }`,
    "variables": map[string]any{
        "ids":      ids,
        "nomeLike": nomeLike,
    },
}
// Envia POST para {ESTOQUE_URL}/graphql, decodifica { data, errors }
// e retorna []*model.Produto (ou propaga erro GraphQL se houver falha).
```

Isso mostra na prática que o GraphQL no projeto funciona tanto na **borda (Frontend → Gateway)** quanto **entre serviços internos (Principal → Estoque)**.

### 4.3 Tratamento de Erros no GraphQL

Diferente do REST (que usa status HTTP `400`, `404`, `409`, `422` para erros de negócio), no GraphQL uma resposta com erro de validação ou regra de negócio retorna **HTTP `200 OK`** com um array padrão `errors` no corpo JSON:

```json
{
  "errors": [
    {
      "message": "pedido não encontrado",
      "path": ["removerPedido"]
    }
  ],
  "data": null
}
```

- Se o usuário enviar um tipo errado (ex.: passar string onde o schema espera `Int!`), o próprio motor do `gqlgen` rejeita **antes mesmo de chamar o resolver**.
- Se o erro for de negócio (e-mail inválido, quantidade ≤ 0, produto inexistente, pedido inexistente), o resolver retorna um `error` em Go e o `gqlgen` formata automaticamente no array `errors` com o `path` da operação que falhou.

---

## 5. WebSocket e GraphQL Subscriptions em Profundidade

Subscriptions são o mecanismo oficial do GraphQL para **comunicação orientada a eventos em tempo real (server push)**. No projeto existem duas:
1. **`pedidoAtualizado`**: avisa cada mudança de estado de um pedido (`estoque_ok`, `pagamento.criado` com `urlCheckout`, `aprovado`, `recusado`, `enviado`).
2. **`promocaoGerada(categorias: [String!]!)`**: entrega ofertas em tempo real filtradas pelas categorias escolhidas pelo usuário.

### 5.1 O Protocolo `graphql-ws` (o que trafega no cabo)

O WebSocket puro é apenas um túnel bidirecional de mensagens. Por cima dele, usamos o subprotocolo padrão moderno **`graphql-ws`**, que define os tipos de mensagens trocadas entre Angular e Go:

```mermaid
sequenceDiagram
    participant FE as Angular (Browser)
    participant GQL as MS Principal (gqlgen WS)
    participant HUB as Hub em Memória (Go Channels)

    Note over FE,GQL: Fase 1 — Upgrade HTTP para WebSocket
    FE->>GQL: GET /api/graphql (Upgrade: websocket, Sec-WebSocket-Protocol: graphql-ws)
    GQL-->>FE: HTTP 101 Switching Protocols

    Note over FE,GQL: Fase 2 — Handshake graphql-ws
    FE->>GQL: { "type": "connection_init" }
    GQL-->>FE: { "type": "connection_ack" }

    Note over FE,HUB: Fase 3 — Assinatura (pode abrir várias na mesma conexão!)
    FE->>GQL: { "id": "1", "type": "subscribe", "payload": { "query": "subscription { pedidoAtualizado { tipo pedidoId situacao urlCheckout } }" } }
    GQL->>HUB: Hub.Subscribe() -> cria chan com buffer

    Note over FE,HUB: Fase 4 — Entrega de eventos (Server Push)
    HUB->>GQL: Envia EventoPedido no chan
    GQL-->>FE: { "id": "1", "type": "next", "payload": { "data": { "pedidoAtualizado": { ... } } } }

    Note over FE,HUB: Fase 5 — Encerramento limpo
    FE->>GQL: { "id": "1", "type": "complete" }
    GQL->>HUB: ctx.Done() -> Hub.Unsubscribe(ch)
```

> **Multiplexação:** Repare no campo `"id": "1"` nos frames acima. O navegador abre **uma única conexão WebSocket** com `ws://localhost:8080/api/graphql` e consegue manter simultaneamente a Subscription `pedidoAtualizado` (`id: "1"`) e a Subscription `promocaoGerada` (`id: "2"`), podendo cancelar uma sem derrubar a outra.

### 5.2 Lado do Servidor: Resolvers de Subscription + Hubs (`hub.go` e `promocoes_hub.go`)

No `gqlgen`, a assinatura de um resolver de Subscription sempre retorna um **canal somente leitura** (`<-chan *model.Tipo`). Enquanto o canal estiver aberto, cada valor publicado nele é serializado como um frame `next` (respeitando apenas os campos que o cliente pediu na query da Subscription!).

**Resolver (`ms-principal/graph/schema.resolvers.go`):**
```go
func (r *subscriptionResolver) PedidoAtualizado(ctx context.Context) (<-chan *model.EventoPedido, error) {
    ch := r.HubPedidos.Subscribe()

    // Goroutine de limpeza: evita vazamento de memória quando o cliente desconecta
    go func() {
        <-ctx.Done()
        r.HubPedidos.Unsubscribe(ch)
    }()

    return ch, nil
}
```

**Hub de Pedidos (`ms-principal/hub.go`) — Broadcast com canal bufferizado e não-bloqueante:**
```go
func (h *Hub) Subscribe() chan *model.EventoPedido {
    ch := make(chan *model.EventoPedido, 20) // buffer de 20 eventos por cliente
    h.mu.Lock()
    h.clientes[ch] = struct{}{}
    h.mu.Unlock()
    return ch
}

func (h *Hub) Broadcast(ev *model.EventoPedido) {
    h.mu.Lock()
    defer h.mu.Unlock()

    for ch := range h.clientes {
        select {
        case ch <- ev: // entrega imediata
        default:       // cliente lento/buffer cheio: descarta só para ele, não trava os demais
        }
    }
}
```

**Hub de Promoções (`ms-principal/promocoes_hub.go`) — Filtragem no servidor por argumento GraphQL:**
Diferente de `pedidoAtualizado`, a Subscription `promocaoGerada(categorias: ["A", "C"])` recebe argumentos. O hub registra o conjunto de categorias de cada assinante e filtra **antes** de enviar pelo WebSocket:

```go
func (h *PromocoesHub) Broadcast(promo *model.Promocao) {
    h.mu.Lock()
    defer h.mu.Unlock()

    for _, sub := range h.assinantes {
        if !sub.categorias[promo.Categoria] {
            continue // cliente não assinou esta categoria; não gera tráfego WS
        }
        select {
        case sub.ch <- promo:
        default:
        }
    }
}
```

### 5.3 Lado do Cliente: Como o Angular gerencia o WebSocket

No frontend Angular, existem dois pontos-chave de arquitetura para as Subscriptions:

1. **Roteamento automático HTTP vs WebSocket (`frontend/src/app/app.config.ts`):**
   Queries e Mutations são encaminhadas via HTTP `POST` (`http://localhost:8080/api/graphql`), enquanto Subscriptions são roteadas para o cliente WebSocket (`ws://localhost:8080/api/graphql`) usando o protocolo `graphql-ws`.

```typescript
// Conceito do roteamento HTTP vs WS no cliente GraphQL do Angular
const httpLink = httpLinkFactory.create({ uri: 'http://localhost:8080/api/graphql' });
const wsLink = new GraphQLWsLink(createClient({ url: 'ws://localhost:8080/api/graphql' }));

const link = split(
  ({ query }) => {
    const def = getMainDefinition(query);
    return def.kind === 'OperationDefinition' && def.operation === 'subscription';
  },
  wsLink,   // operation === 'subscription' -> WebSocket
  httpLink, // query ou mutation -> HTTP POST
);
```

2. **Dois ciclos de vida diferentes para as duas Subscriptions:**
   - **`pedidoAtualizado` (global — iniciado no componente raiz `App`):** fica ativo durante toda a sessão do navegador, independente da rota atual (`/`, `/carrinho`, `/pedidos`). Assim, se o usuário fizer um pedido e voltar para o catálogo, o toast com o link de pagamento aparece normalmente sobre qualquer tela.
   - **`promocaoGerada(categorias)` (sob demanda — gerenciado no `NotificacoesService`):** só é assinado quando o usuário registra interesse na tela `/notificacoes`. Se ele alterar as categorias (ex.: de `["A"]` para `["B", "C"]`), a assinatura antiga é encerrada (`unsubscribe`) e uma nova é aberta com os novos argumentos; se cancelar o interesse, a assinatura é encerrada enviando o frame `complete` ao servidor.

---

## 6. Como o Frontend Angular Consome Queries, Mutations e Subscriptions

O frontend organiza o consumo GraphQL por domínio dentro de `frontend/src/app/features/services/` e usa **`signal`** do Angular para propagar atualizações de forma reativa para os componentes.

| Serviço Angular | Arquivo | Operações GraphQL usadas | Transporte |
|---|---|---|---|
| `ProdutosService` | `services/produtos.ts` | Query `produtos(ids, nomeLike)` | HTTP `POST` |
| `PedidosService` | `services/pedidos.ts` | Query `pedidos`, Query `produtos(ids)`, Mutations `criarPedido` / `removerPedido`, Subscription `pedidoAtualizado` | HTTP `POST` + WebSocket |
| `NotificacoesService` | `services/notificacoes.ts` | Mutations `registrarInteresse` / `cancelarInteresse`, Subscription `promocaoGerada(categorias)` | HTTP `POST` + WebSocket |

### Fluxo reativo de um evento no `PedidosService`

```typescript
// Quando chega um frame "next" na Subscription pedidoAtualizado:
// 1. Atualiza o signal de pedidos em memória (muda o badge na tela /pedidos na hora)
this.pedidos.update(lista =>
  lista.map(p => p.id === evento.pedidoId ? { ...p, situacao: evento.situacao } : p)
);

// 2. Dispara o feedback visual global pelo ToastService
// (para "pagamento.criado", inclui o link clicável evento.urlCheckout e duracaoMs = null)
this.toastService.exibir(mensagemDoEvento, duracao);
```

### Como demonstrar ao vivo no DevTools durante a apresentação

1. **Queries e Mutations (aba Network → Fetch/XHR):**
   - Clique em qualquer chamada `graphql` → aba **Payload** mostra `{ query, variables }` e aba **Response** mostra `{ data: { ... } }` contendo **exatamente** os campos solicitados.
2. **Subscriptions (aba Network → WS):**
   - Clique na conexão `graphql` (`ws://localhost:8080/api/graphql`, status `101 Switching Protocols`) → aba **Messages**.
   - Mostre o handshake `connection_init` / `connection_ack`, o frame `subscribe` com a query GraphQL, e os frames `next` chegando em tempo real assim que um pedido muda de status ou uma promoção é gerada.

---

## 7. Perguntas que a Professora Pode Fazer (Foco em GraphQL)

### 1. Qual é a principal diferença entre REST e GraphQL no projeto de vocês?
No REST teríamos múltiplos endpoints acoplados a recursos (`GET /api/produtos`, `POST /api/pedidos`, `DELETE /api/pedidos/:id`, além de um endpoint SSE `/api/eventos`). No GraphQL temos um **único endpoint (`/api/graphql`)** com **contrato fortemente tipado (`schema.graphqls`)**, onde o cliente escolhe exatamente quais campos quer receber (evitando *overfetching* e *underfetching*) e ainda usa o mesmo contrato para tempo real via Subscriptions.

### 2. Vocês usaram abordagem *Schema-First* ou *Code-First*? Por quê?
**Schema-First** (com `gqlgen` em Go). Primeiro definimos o contrato em `schema.graphqls`, que funciona como documentação viva e contrato de API entre backend e frontend. A partir dele, o `gqlgen` gera os models (`models_gen.go`) e as interfaces dos resolvers, garantindo checagem de tipos em tempo de compilação no Go.

### 3. Por que Queries em GraphQL usam `HTTP POST` em vez de `HTTP GET`?
Porque uma query GraphQL pode ser grande, aninhada e carregar objetos complexos em `variables`, o que estouraria limites de tamanho de URL ou ficaria difícil de serializar em query strings. Usando `POST` com corpo JSON `{ "query": "...", "variables": { ... } }`, tanto Queries quanto Mutations seguem um envelope uniforme. (Obs.: o trade-off é perder cache HTTP nativo de navegador/CDN por URL, o que em produção pode ser mitigado com *Persisted Queries* via `GET`).

### 4. Como funciona o tratamento de erros no GraphQL comparado ao REST?
Em GraphQL, erros de validação de schema ou de regra de negócio normalmente retornam **HTTP `200 OK`** com a chave `"errors"` no JSON (`{ "data": null, "errors": [{ "message": "...", "path": [...] }] }`). Isso acontece porque uma mesma requisição GraphQL pode executar múltiplas operações e retornar **sucesso parcial** (parte em `data`, parte em `errors`). Por isso o frontend sempre precisa inspecionar `response.errors`, e não apenas o status HTTP.

### 5. Por que vocês escolheram WebSocket (GraphQL Subscriptions) em vez de Polling ou SSE?
- **Contra Polling:** evitamos requisições repetitivas desnecessárias perguntando "o pedido mudou?"; o servidor empurra o dado no instante em que o estado muda.
- **Contra SSE:** SSE exige um endpoint fora do GraphQL, é unidirecional e não se integra nativamente ao schema tipado. Com **GraphQL Subscriptions sobre WebSocket (`graphql-ws`)**, mantemos o mesmo endpoint `/api/graphql`, passamos argumentos tipados (`promocaoGerada(categorias: ["A", "C"])`), selecionamos apenas os campos desejados e multiplexamos múltiplas assinaturas na mesma conexão TCP.

### 6. Como o servidor sabe limpar recursos quando um usuário fecha a aba do navegador?
No `gqlgen`, cada resolver de Subscription recebe um `ctx context.Context`. Quando o navegador fecha a aba ou envia o frame `complete` (unsubscribe), o servidor cancela esse contexto. Uma goroutine esperando `<-ctx.Done()` chama `Unsubscribe(ch)`, removendo o canal do Hub em memória e evitando vazamento de memória (*memory leak*).

### 7. O que acontece se um cliente WebSocket ficar lento ou travar? Ele trava os outros usuários?
Não. Nos hubs (`hub.go` e `promocoes_hub.go`), cada cliente tem um canal com buffer (20 eventos) e o envio no `Broadcast` usa um bloco `select` com `default`. Se o buffer de um cliente lento encher, o evento é descartado **somente para aquele cliente**, sem bloquear o loop de envio para os demais assinantes.

### 8. Por que `urlCheckout` não tem `!` no schema (`urlCheckout: String`)?
Porque o tipo `EventoPedido` representa todos os eventos do ciclo de vida do pedido (`pedido.estoque_ok`, `pagamento.criado`, `pagamento.aprovado`, `pedido.enviado`, etc.), mas o link de checkout só existe no evento `pagamento.criado`. Deixá-lo anulável no contrato comunica explicitamente ao frontend (e gera `*string` em Go) que esse campo pode vir `null` nos outros eventos.

### 9. Por que vocês não usam o mesmo tipo para retorno da Query e argumento da Mutation?
A especificação do GraphQL proíbe usar `type` (Output Type) como argumento; argumentos estruturados precisam ser declarados como `input` (Input Object Type). O motivo é que `type` pode conter campos com argumentos ou referências circulares que dependem de execução de resolvers, enquanto `input` precisa ser uma árvore simples de valores serializáveis enviados pelo cliente.

### 10. Como funciona a filtragem de promoções na Subscription `promocaoGerada`?
O cliente passa o filtro diretamente como argumento GraphQL: `promocaoGerada(categorias: ["A", "C"])`. O servidor armazena esse conjunto de categorias junto ao canal do cliente no `PromocoesHub` e, quando chega uma nova promoção, faz a filtragem **no lado do servidor**. O cliente nunca recebe dados de categorias que não assinou.

### 11. Onde o GraphQL é usado de servidor para servidor no projeto?
Na consulta de produtos: o **MS Principal** (`:8080/api/graphql`) não guarda o saldo dos produtos; o resolver `Query.produtos` dele faz uma chamada GraphQL `POST` para o **MS Estoque** (`:8081/graphql`), repassando os filtros `ids` e `nomeLike` via `variables` e devolvendo os produtos com saldo disponível ao frontend.

### 12. Quais cuidados de segurança ou performance existem ao expor uma API GraphQL em produção?
Como o cliente monta a própria query, em produção é importante adicionar:
- **Limite de profundidade e complexidade de query** (evita queries maliciosas profundamente aninhadas que derrubam o servidor).
- **DataLoader** (resolve o problema de consultas **N+1** quando há listas com sub-objetos que disparam uma consulta por item).
- **Desabilitar Introspection em produção** (se a API for privada) e autenticar tanto o header HTTP (`Authorization`) quanto o `connection_init` do WebSocket (`connectionParams`).