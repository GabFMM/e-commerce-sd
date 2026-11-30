# Uso da API

API do **MS Principal**. Toda a comunicação entre o frontend e o MS Principal usa um único endpoint **GraphQL** (HTTP `POST` para Queries/Mutations e WebSocket para Subscriptions).

- **GraphQL (HTTP):** `http://localhost:8080/api/graphql`
- **GraphQL Subscriptions (WebSocket):** `ws://localhost:8080/api/graphql` (subprotocolo `graphql-ws`)
- **Content-Type:** `application/json`

> O único fluxo que permanece em REST/Webhook é a comunicação externa de pagamento: Mock de pagamento (`http://localhost:8082`) ↔ MS Pagamento (`http://localhost:8083/webhook/pagamento`).

## Pré-requisitos

- RabbitMQ rodando (`localhost:5672`) e filas configuradas.
- MS Principal, Estoque, Pagamento, Entrega, Promoções e Mock de Pagamento no ar.

---

## Queries

O endpoint aceita `POST` com um JSON contendo `query` e, opcionalmente, `variables`.

### Listar produtos disponíveis (todos)

```bash
curl -X POST http://localhost:8080/api/graphql \
  -H "Content-Type: application/json" \
  -d '{"query":"query { produtos { id nome categoria quantidadeDisponivel } }"}'
```

### Listar produtos filtrando por IDs ou nome

```bash
curl -X POST http://localhost:8080/api/graphql \
  -H "Content-Type: application/json" \
  -d '{"query":"query { produtos(ids: [1, 2], nomeLike: \"Note\") { id nome categoria quantidadeDisponivel } }"}'
```

> Os produtos são consultados em tempo real no **MS Estoque** (`POST http://127.0.0.1:8081/graphql`). Apenas produtos com saldo disponível (`quantidade - reservados > 0`) são retornados.

### Listar pedidos

```bash
curl -X POST http://localhost:8080/api/graphql \
  -H "Content-Type: application/json" \
  -d '{"query":"query { pedidos { id situacao produtos { produtoId quantidade } } }"}'
```

---

## Mutations

### Criar pedido

```bash
curl -X POST http://localhost:8080/api/graphql \
  -H "Content-Type: application/json" \
  -d '{"query":"mutation { criarPedido(request: { itens: [{ produtoId: 1, quantidade: 2 }, { produtoId: 2, quantidade: 1 }] }) }"}'
```

Resposta:

```json
{"data":{"criarPedido":true}}
```

### Remover pedido

```bash
curl -X POST http://localhost:8080/api/graphql \
  -H "Content-Type: application/json" \
  -d '{"query":"mutation { removerPedido(request: { id: 12 }) }"}'
```

Resposta:

```json
{"data":{"removerPedido":true}}
```

### Registrar interesse em promoções

Categorias válidas: `A`, `B`, `C`. O processamento é assíncrono (publicado em `interesse.promocao` e salvo pelo MS Promoções); categorias fora de `A`/`B`/`C` são ignoradas.

```bash
curl -X POST http://localhost:8080/api/graphql \
  -H "Content-Type: application/json" \
  -d '{"query":"mutation { registrarInteresse(request: { email: \"seu-email@exemplo.com\", categorias: [\"A\", \"C\"] }) }"}'
```

Resposta:

```json
{"data":{"registrarInteresse":true}}
```

### Cancelar interesse em promoções

```bash
curl -X POST http://localhost:8080/api/graphql \
  -H "Content-Type: application/json" \
  -d '{"query":"mutation { cancelarInteresse(request: { email: \"seu-email@exemplo.com\" }) }"}'
```

Resposta:

```json
{"data":{"cancelarInteresse":true}}
```

Erros de validação (e-mail inválido, quantidade ≤ 0, produto inexistente, item duplicado, pedido inexistente) são retornados no campo padrão `errors` da resposta GraphQL.

---

## Subscriptions (WebSocket)

As notificações em tempo real usam **GraphQL Subscriptions** sobre WebSocket em `ws://localhost:8080/api/graphql` (protocolo `graphql-ws`).

### 1. `pedidoAtualizado`

Notifica cada mudança de estado de um pedido:

```graphql
subscription {
  pedidoAtualizado {
    tipo
    pedidoId
    situacao
    urlCheckout
  }
}
```

Eventos emitidos:

| `tipo` | `situacao` | Observação |
|---|---|---|
| `pedido.estoque_ok` | `ESTOQUE_DISPONIVEL` | Reserva confirmada pelo MS Estoque |
| `estoque.indisponivel` | `ESTOQUE_INDISPONIVEL` | Saldo insuficiente |
| `pagamento.criado` | `ESTOQUE_DISPONIVEL` | Inclui `urlCheckout` para o Mock de Pagamento |
| `pagamento.aprovado` | `PAGAMENTO_APROVADO` | Retorno positivo do webhook |
| `pagamento.recusado` | `PAGAMENTO_RECUSADO` | Retorno negativo do webhook ou mock fora do ar |
| `pedido.enviado` | `ENVIADO` | Despacho concluído pelo MS Entrega |

- Eventos enviados enquanto não há cliente conectado são descartados; ao conectar/reconectar, o cliente pode sincronizar o estado com a query `pedidos`.

### 2. `promocaoGerada(categorias)`

Notifica em tempo real quando o MS Promoções gera novas ofertas, filtrando a entrega no servidor conforme as categorias inscritas:

```graphql
subscription {
  promocaoGerada(categorias: ["A", "C"]) {
    categoria
    produto
    desconto
    mensagem
  }
}
```

- Somente promoções cuja `categoria` esteja na lista `categorias` informada na assinatura são enviadas àquele cliente.
- Se `categorias` for alterada ou o interesse for cancelado no frontend, a assinatura é atualizada ou encerrada.

---

## Dica (Windows)

No CMD/PowerShell as aspas simples não funcionam no `curl`. Salve o corpo JSON da operação GraphQL em um arquivo e use:

```bash
curl -X POST http://localhost:8080/api/graphql -H "Content-Type: application/json" -d @consulta.json
```