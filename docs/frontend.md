# Frontend (Angular)

Este documento explica como o frontend funciona: estrutura, rotas, serviços, comunicação via GraphQL (Queries, Mutations e Subscriptions por WebSocket) e o fluxo de pagamento. Os outros documentos complementam este:

- [`backend.md`](backend.md): microsserviços, bancos e infraestrutura.
- [`rabbitmq-e-eventos.md`](rabbitmq-e-eventos.md): filas, eventos, segurança das mensagens, Subscriptions e webhook.
- [`USOAPI.md`](USOAPI.md): referência das operações GraphQL.

## 1. Visão geral

- Aplicação Angular (componentes standalone e `signal` para estado), servida pelo `ng serve` em `http://localhost:4200`.
- O frontend conversa com **um único backend**, o MS Principal, exclusivamente via **GraphQL**:
  - **Queries e Mutations:** `POST http://localhost:8080/api/graphql`
  - **Subscriptions (tempo real):** `ws://localhost:8080/api/graphql` (protocolo `graphql-ws`)
- Exceção: a página do **mock de pagamento** chama diretamente o mock em Go via REST (`http://localhost:8082`). Em um sistema real, essa etapa seria uma página externa do provedor de pagamento.
- Tanto o status dos pedidos quanto as promoções das categorias inscritas chegam em tempo real por **GraphQL Subscriptions**, sem polling.

```mermaid
flowchart LR
    FE["Frontend Angular :4200"]
    PR["MS Principal :8080 (GraphQL HTTP + WS)"]
    MK["Mock de pagamento :8082"]
    FE -- "Queries / Mutations (POST /api/graphql)" --> PR
    PR -- "Subscriptions (WS /api/graphql)" --> FE
    FE -- "POST /checkout/id (REST)" --> MK
```

## 2. Estrutura de pastas

Estrutura em `src/app/`:

```text
src/app/
├── app.ts / app.html / app.routes.ts / app.config.ts
├── layout/
│   └── header/header.ts            # cabeçalho com a navegação
└── features/
    ├── catalogo/                   # lista e pesquisa de produtos
    ├── carrinho/                   # produtos escolhidos e criação do pedido
    ├── pedidos/                    # lista de pedidos, situação, pagar, remover
    ├── notificacoes/               # inscrição/cancelamento de promoções por categoria
    ├── mock-pagamento/             # página de checkout simulada
    ├── toast-container/            # notificações no canto da tela
    └── services/
        ├── produtos.ts
        ├── carrinho.ts
        ├── pedidos.ts              # queries, mutations e subscription pedidoAtualizado
        ├── notificacoes.ts         # mutations de interesse e subscription promocaoGerada
        └── toast.ts                # serviço de toasts na tela
```

> **Atenção ao nome:** `notificacoes` (inscrição em promoções por categoria) e `toast` (aviso visual no canto da tela) são coisas diferentes. Quando uma promoção chega pela Subscription do `NotificacoesService`, ele dispara um toast usando o `ToastService`.

## 3. Rotas

| Rota | Componente | Função |
|---|---|---|
| `/` | `Catalogo` | Lista e pesquisa produtos |
| `/carrinho` | `Carrinho` | Define quantidades e cria o pedido |
| `/pedidos` | `Pedidos` | Lista pedidos e suas situações |
| `/notificacoes` | `Notificacoes` | Cadastro e cancelamento de interesse em promoções |
| `/mock-pagamento/:pedidoId` | `MockPagamento` | Aprovar ou recusar o pagamento (mock) |
| `**` | redireciona para `/` | Rota desconhecida |

## 4. Componente raiz (`App`)

No componente raiz, a assinatura de atualizações de pedidos é iniciada uma única vez na inicialização da aplicação, e o container de toasts fica acima do `<router-outlet/>`:

```html
<app-header/>
<app-toast-container />
<router-outlet/>
```

Duas decisões importantes:

1. **A Subscription `pedidoAtualizado` é aberta no `App`, uma única vez.** Se ficasse em um componente de página (como na tela de pedidos), ela seria encerrada ao trocar de rota e os eventos recebidos nesse intervalo seriam perdidos. No `App`, a conexão vive enquanto a aplicação estiver aberta.
2. **O `<app-toast-container />` fica fora do `<router-outlet>`.** Por isso tanto os avisos de pedido quanto os toasts de promoção aparecem em qualquer página.

## 5. Serviços

### 5.1 `ProdutosService`

Executa a query GraphQL `produtos(ids, nomeLike)` em `POST /api/graphql`:

- `nomeLike`: busca por nome (parcial, sem diferenciar maiúsculas).
- `ids`: lista de IDs para buscar produtos específicos.

Retorna `ProdutoDTO[]`: `{ id, nome, categoria, quantidadeDisponivel }`.

> O MS Estoque só devolve produtos com saldo disponível maior que zero (`quantidade - reservados > 0`). Veja os pontos de atenção na seção 10.

### 5.2 `CarrinhoService`

Guarda dois conjuntos de dados, ambos em memória (somem ao recarregar a página):

- `produtos` (signal): produtos marcados no catálogo, ainda sem quantidade definida.
- `produtosProntos`: produtos com a quantidade escolhida (`{ produtoId, quantidade }`).

Métodos principais: `adicionarProduto`, `removerProduto`, `adicionarProdutoPronto` (cria ou atualiza a quantidade, sem duplicar o mesmo produto), `temProdutoPronto` e `limpar` (remove do carrinho os produtos que já têm quantidade, depois de criar o pedido).

### 5.3 `PedidosService`

Concentra as operações GraphQL de pedidos e mantém um `signal` com a lista atual (`PedidoResponse[]`: `id`, `situacao` e `produtos`).

| Método | Operação GraphQL | O que faz |
|---|---|---|
| `recarregarPedidos()` | Query `pedidos` | Busca pedidos e substitui a lista no signal |
| `getPedidos()` | — | Devolve a lista atual (lê o signal) |
| `criarPedido(produtosProntos)` | Mutation `criarPedido` | Envia `{ itens: [{ produtoId, quantidade }] }` |
| `removerPedido(id)` | Mutation `removerPedido` | Exclui o pedido no backend e remove da lista local |
| `obterProdutosPedido(id)` | Query `produtos(ids)` | Busca os dados dos produtos vinculados ao pedido |
| `obterQuantidadeRequisitada(pedidoId, produtoId)` | — | Quantidade pedida de um produto |
| Subscription de pedidos | Subscription `pedidoAtualizado` | Atualiza a situação do pedido e dispara toasts em tempo real |

O construtor já chama `recarregarPedidos()`, então a lista é carregada assim que o serviço é criado na inicialização do `App`.

### 5.4 `ToastService` e `ToastContainer`

O `ToastService` guarda a lista de notificações em um signal. O método `exibir(dados, duracaoMs)` adiciona uma notificação; com `duracaoMs = null` ela só some quando o usuário fecha. O padrão é 6000 ms.

O `ToastContainer` desenha as notificações no canto superior direito (`position: fixed`), com animação de entrada, botão de fechar e link opcional. A cor depende do tipo:

| Tipo | Cor |
|---|---|
| `sucesso` | verde |
| `erro` | vermelho |
| `aviso` | laranja |
| `info` | azul |
| `promocao` | roxo (usado só nas promoções recebidas pela Subscription `promocaoGerada`) |

### 5.5 `NotificacoesService` (promoções)

Gerencia o interesse em promoções e a recepção em tempo real via GraphQL:

- **Registrar interesse:** executa a mutation `registrarInteresse(email, categorias)` e abre (ou reinscreve) a Subscription `promocaoGerada(categorias)` com as categorias escolhidas (`A`, `B`, `C`).
- **Receber promoções:** a cada promoção recebida pela Subscription, dispara um toast **roxo** (tipo `promocao`) exibindo categoria, produto e desconto.
- **Cancelar interesse:** executa a mutation `cancelarInteresse(email)` e encerra a Subscription `promocaoGerada` para interromper os toasts.

## 6. Páginas

- **Catálogo:** carrega todos os produtos ao abrir. A pesquisa dispara com Enter ou ao clicar na lupa. O botão "Adicionar no carrinho" fica desabilitado se o produto está sem saldo ou já está no carrinho.
- **Carrinho:** define a quantidade de cada produto e dispara a mutation `criarPedido`.
- **Pedidos:** lista os pedidos com o ID e um badge colorido da situação. Cada pedido tem três ações: **Pagar** (aparece só quando a situação é `ESTOQUE_DISPONIVEL` e leva a `/mock-pagamento/{id}`), **Ver produtos** (diálogo com os produtos e quantidades) e **Remover** (ícone de lixeira).
- **Notificações:** escolha das categorias `A`, `B` e `C` e do e-mail. O formulário tem dois botões: **Enviar** (habilitado com e-mail e ao menos uma categoria; registra o interesse e abre a Subscription) e **Cancelar interesse** (habilitado com e-mail preenchido; remove o cadastro, desmarca as categorias e encerra a Subscription). Falhas das mutations aparecem como mensagem de erro na própria tela.
- **Mock de pagamento:** mostra os botões "Aprovar" e "Recusar" (seção 8).

Cores dos badges de situação:

| Situação | Cor |
|---|---|
| `CRIADO` | cinza |
| `ESTOQUE_DISPONIVEL` | azul |
| `ESTOQUE_INDISPONIVEL` | vermelho |
| `PAGAMENTO_APROVADO` | verde-água |
| `PAGAMENTO_RECUSADO` | vermelho |
| `ENVIADO` | verde |

## 7. GraphQL Subscriptions e toasts

O cliente GraphQL (configurado em `app.config.ts`) roteia Queries e Mutations para `http://localhost:8080/api/graphql` via HTTP e Subscriptions para `ws://localhost:8080/api/graphql` via WebSocket (`graphql-ws`). O lado do servidor está detalhado em [`rabbitmq-e-eventos.md`](rabbitmq-e-eventos.md#7-graphql-subscriptions-websocket).

### 7.1 Subscription `pedidoAtualizado`

A cada evento recebido (`{ tipo, pedidoId, situacao, urlCheckout? }`), o `PedidosService`:
1. Atualiza a situação do pedido correspondente no `signal` (ou recarrega a lista se necessário).
2. Dispara o toast correspondente:

| `tipo` do evento | Toast | Texto |
|---|---|---|
| `pedido.estoque_ok` | azul (`info`) | "Estoque confirmado" |
| `estoque.indisponivel` | vermelho (`erro`) | "Estoque indisponível" |
| `pagamento.criado` | laranja (`aviso`), **com link**, fica até fechar | "Aguardando pagamento" |
| `pagamento.aprovado` | verde (`sucesso`) | "Pagamento aprovado" |
| `pagamento.recusado` | vermelho (`erro`) | "Pagamento recusado" |
| `pedido.enviado` | verde (`sucesso`) | "Pedido enviado" |

### 7.2 Subscription `promocaoGerada(categorias)`

Quando o usuário registra interesse em categorias (por exemplo `["A", "C"]`), o `NotificacoesService` assina `promocaoGerada(categorias: ["A", "C"])`. O MS Principal filtra os eventos `promocao.gerada` recebidos do RabbitMQ e entrega ao navegador apenas as promoções das categorias selecionadas, exibidas via `ToastService` em um toast roxo. Ao cancelar o interesse, a inscrição é encerrada.

## 8. Fluxo de pagamento no frontend

```mermaid
sequenceDiagram
    participant U as Usuário
    participant FE as Frontend
    participant MK as Mock Go :8082
    participant PG as MS Pagamento :8083

    Note over FE: Subscription pedidoAtualizado entrega pagamento.criado com urlCheckout
    FE->>U: Toast laranja com link (ou botão Pagar em /pedidos)
    U->>FE: Abre /mock-pagamento/1
    U->>FE: Clica em Aprovar ou Recusar
    FE->>MK: POST /checkout/1 com status APROVADO ou RECUSADO
    MK->>PG: POST /webhook/pagamento
    PG-->>MK: 200 ok
    MK-->>FE: 200 ok
    Note over FE: Subscription pedidoAtualizado entrega pagamento.aprovado ou recusado
```

Duas formas de chegar à página de pagamento:

1. **O link do toast** (`urlCheckout`), que abre uma nova aba.
2. **O botão "Pagar"** na página de pedidos, útil quando o toast foi fechado ou a página foi recarregada. Funciona porque a URL segue um padrão fixo (`/mock-pagamento/{id}`).

A página `MockPagamento` lê o `pedidoId` da rota e tem cinco estados: aguardando, enviando, aprovado, recusado e erro. A mensagem de erro vem do campo `erro` da resposta do mock (por exemplo, "cobrança não encontrada ou já respondida").

> O resultado do pagamento **não atualiza a lista de pedidos pela própria página do mock**. Quem atualiza é a Subscription `pedidoAtualizado`, na conexão WebSocket da aba principal.

## 9. Como rodar

```bash
make frontend        # npm install e ng serve (http://localhost:4200)
make dev             # sobe o projeto completo, incluindo o frontend
```

O backend precisa estar no ar para as páginas funcionarem.

## 10. Pontos de atenção e limitações

- **URLs fixas no código** (`http://localhost:8080/api/graphql`, `ws://localhost:8080/api/graphql`, `http://localhost:8082`). Para outros ambientes, vale centralizá-las em arquivos de `environment`.
- **Diálogo "Ver produtos" pode vir incompleto.** Ele consulta `produtos(ids: [...])` via GraphQL, que só devolve produtos com saldo disponível maior que zero. Se um pedido reservar todo o saldo restante de um produto, esse produto some do diálogo (o saldo disponível passa a ser zero).
- **O carrinho é volátil:** fica só em memória; recarregar a página limpa tudo.
- **Inscrição de promoções em memória no navegador:** o cadastro de interesse fica persistido em `db_promocoes` (tabela `interesses`, no MS Promoções), mas a assinatura WebSocket `promocaoGerada` só existe enquanto a aba estiver aberta e é aberta apenas ao clicar em **Enviar**. Ao recarregar a página, a assinatura se perde e os toasts de promoção só voltam depois de registrar o interesse novamente.
- **Eventos perdidos:** se o navegador estiver fechado quando um evento de pedido ocorre, não há toast. O estado correto é recuperado ao reabrir pela query `pedidos`, mas o aviso em si é perdido.
- **O link de pagamento depende do mock:** o botão "Pagar" abre uma página que só funciona se o mock estiver no ar e a cobrança ainda estiver pendente.