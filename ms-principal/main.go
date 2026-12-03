package main

import (
	"context"
	"crypto/ed25519"
	"e-commerce-sd/data"
	"e-commerce-sd/ms-principal/dto"
	"e-commerce-sd/ms-principal/graph"
	"e-commerce-sd/ms-principal/service"
	"e-commerce-sd/seguranca"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"

	"github.com/99designs/gqlgen/graphql"
	gqlhandler "github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/vektah/gqlparser/v2/ast"
)

const NomeExchange = "eCommerce"
const NomeServico = "principal"
const NomeFila = "principal"

// O *amqp.Channel não é thread-safe para publicar: com HTTP várias
// requisições podem chamar publicar() ao mesmo tempo.
var publishMu sync.Mutex

// Encerra o MS
func failOnError(err error, msg string) {
	if err != nil {
		log.Panicf("%s: %s", msg, err)
	}
}

// Não encerra o MS
func printOnError(err error, msg string) {
	if err != nil {
		log.Printf("%s: %s\n", msg, err)
	}
}

// Os tipos vivem em ms-principal/dto porque o package graph (resolvers) não pode
// importar o main. Os aliases mantêm o resto do main inalterado.
type PayloadEvento = dto.EventoPedido
type InteresseDTO = dto.InteresseDTO

// Origens autorizadas a abrir WebSocket (Subscriptions) no /api/graphql.
// Formato host:porta, como o OriginPatterns do coder/websocket espera.
var origensWebSocket = []string{"localhost:4200", "127.0.0.1:4200"}

func main() {
	// Conecta já na subida: se o banco estiver fora, falha agora e não na 1ª requisição
	data.Pool("PRINCIPAL")
	defer data.FecharBancos()

	conn, err := amqp.Dial("amqp://guest:guest@localhost:5672/")
	failOnError(err, "[ERRO-MS-PRINCIPAL] Erro ao conectar ao RabbitMQ")
	defer conn.Close()

	// Canal dedicado para publicar e canal dedicado para consumir
	publishCh, err := conn.Channel()
	failOnError(err, "[ERRO-MS-PRINCIPAL] Erro ao abrir channel de publish")
	defer publishCh.Close()

	consumeCh, err := conn.Channel()
	failOnError(err, "[ERRO-MS-PRINCIPAL] Erro ao abrir channel de consume")
	defer consumeCh.Close()

	msgs, err := consumeCh.Consume(
		NomeFila, // queue
		"",       // id do consumidor
		true,     // auto-ack
		true,     // exclusive
		false,    // no-local
		false,    // no-wait
		nil,      // args
	)
	failOnError(err, "[ERRO-MS-PRINCIPAL] Falha ao registrar na fila do consumidor")

	chavesPublicas, err := seguranca.CarregarTodasChavesPublicas("ms-principal/.chaves/")
	failOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível carregar as chaves públicas")

	chavePrivada, err := seguranca.CarregarChavePrivada("ms-principal/.chaves/principal_private.pem")
	failOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível carregar chave privada")

	// Consumer RabbitMQ em goroutine
	go consumirMensagens(msgs, publishCh, chavePrivada, chavesPublicas)

	// API HTTP
	router := montarRouter(publishCh, chavePrivada)

	srv := &http.Server{
		Addr:    ":8080",
		Handler: router,
	}

	go func() {
		log.Printf("[INFO-MS-PRINCIPAL] API escutando em %s\n", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Panicf("[ERRO-MS-PRINCIPAL] Erro no servidor HTTP: %s", err)
		}
	}()

	// Bloqueia até CTRL+C / SIGTERM
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("[INFO-MS-PRINCIPAL] Encerrando...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	printOnError(srv.Shutdown(ctx), "[ERRO-MS-PRINCIPAL] Erro no shutdown do servidor HTTP")
}

// Monta o roteador Gin com todas as rotas /api/
func montarRouter(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey) *gin.Engine {
	r := gin.Default()

	r.Use(cors.New(cors.Config{
		AllowOrigins: []string{"http://localhost:4200"}, // porta do seu frontend
		AllowMethods: []string{"GET", "POST", "DELETE", "OPTIONS"},
		AllowHeaders: []string{"Content-Type"},
	}))

	api := r.Group("/api")

	graphqlResolver := &graph.Resolver{
		PublicarPedidoCriado: func(pedido dto.PedidoCriadoDTO) error {
			return publicar(publishCh, chavePrivada, "pedido.criado", pedido)
		},
		PublicarPedidoExcluido: func(pedido dto.PedidoDTO) error {
			return publicar(publishCh, chavePrivada, "pedido.excluido", pedido)
		},
		PublicarInteresse: func(interesse dto.InteresseDTO) error {
			return publicar(publishCh, chavePrivada, "interesse.promocao", interesse)
		},
		AssinarPedidos: func() (<-chan dto.EventoPedido, func()) {
			ch := pedidoHub.subscribe()
			return ch, func() { pedidoHub.unsubscribe(ch) }
		},
		AssinarPromocoes: func() (<-chan dto.PromocaoGerada, func()) {
			ch := promoHub.subscribe()
			return ch, func() { promoHub.unsubscribe(ch) }
		},
	}

	graphqlServer := novoServidorGraphQL(graph.NewExecutableSchema(graph.Config{Resolvers: graphqlResolver}))

	api.POST("/graphql", gin.WrapH(graphqlServer))
	// O handshake do WebSocket (Subscriptions) é um GET com Upgrade.
	api.GET("/graphql", gin.WrapH(graphqlServer))


	return r
}

// novoServidorGraphQL replica o que o gqlgen faz no NewDefaultServer (deprecated),
// mas com o upgrade WebSocket aceitando as origens do frontend. Sem isso o
// coder/websocket recusa o handshake do localhost:4200 (origem != host da API).
func novoServidorGraphQL(es graphql.ExecutableSchema) *gqlhandler.Server {
	srv := gqlhandler.New(es)

	srv.AddTransport(transport.Websocket{
		KeepAlivePingInterval: 10 * time.Second,
		Implementation: transport.CoderWebsocketImplementation{
			AcceptOptions: coderws.AcceptOptions{OriginPatterns: origensWebSocket},
		},
	})
	srv.AddTransport(transport.Options{})
	srv.AddTransport(transport.GET{})
	srv.AddTransport(transport.POST{})
	srv.AddTransport(transport.MultipartForm{})

	srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))

	srv.Use(extension.Introspection{})
	srv.Use(extension.AutomaticPersistedQuery{Cache: lru.New[string](100)})

	return srv
}

// Processa mensagens da fila e despacha por routing key.
func consumirMensagens(msgs <-chan amqp.Delivery, publishCh *amqp.Channel,
	chavePrivada ed25519.PrivateKey, chavesPublicas map[string]ed25519.PublicKey) {
	for d := range msgs {
		payload, err := seguranca.AbrirPacote(d.Body, chavesPublicas)
		printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível descriptografar/autenticar/interpretar pacote recebido")
		if err != nil {
			continue
		}

		switch d.RoutingKey {
		case "pagamento.aprovado":
			pagamentoAprovado(payload)
		case "pagamento.recusado":
			pagamentoRecusado(publishCh, chavePrivada, payload)
		case "pedido.enviado":
			pedidoEnviado(payload)
		case "pedido.estoque_ok":
			estoqueOk(payload)
		case "estoque.indisponivel":
			estoqueIndisponivel(publishCh, chavePrivada, payload)
		case "pagamento.criado":
			pagamentoCriado(payload)
		case "promocao.gerada":
			promocaoGerada(payload)
		default:
			log.Printf("[ERRO-MS-PRINCIPAL] routing key inválida: %s\n", d.RoutingKey)
		}
	}
}

func notificarPedidoAtualizado(tipo string, pedidoID int, situacao string) {
	pedidoHub.broadcast(PayloadEvento{
		Tipo:     tipo,
		PedidoID: pedidoID,
		Situacao: situacao,
	})
}

func pagamentoAprovado(payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "PAGAMENTO_APROVADO")
	notificarPedidoAtualizado("pagamento.aprovado", pedidoDTO.Id, "PAGAMENTO_APROVADO")
}

func pagamentoRecusado(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey, payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "PAGAMENTO_RECUSADO")
	notificarPedidoAtualizado("pagamento.recusado", pedidoDTO.Id, "PAGAMENTO_RECUSADO")

	// O MS Estoque devolve a reserva ao consumir pedido.excluido
	err = publicar(publishCh, chavePrivada, "pedido.excluido", pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Falha ao publicar pedido.excluido após pagamento recusado")
}

func pedidoEnviado(payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "ENVIADO")
	notificarPedidoAtualizado("pedido.enviado", pedidoDTO.Id, "ENVIADO")
}

func estoqueOk(payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "ESTOQUE_DISPONIVEL")
	notificarPedidoAtualizado("pedido.estoque_ok", pedidoDTO.Id, "ESTOQUE_DISPONIVEL")
}

func estoqueIndisponivel(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey, payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "ESTOQUE_INDISPONIVEL")
	notificarPedidoAtualizado("estoque.indisponivel", pedidoDTO.Id, "ESTOQUE_INDISPONIVEL")

	err = publicar(publishCh, chavePrivada, "pedido.excluido", pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Falha ao publicar pedido.excluido após estoque indisponível")
}

// Cria o pacote assinado e publica no exchange. Seguro para uso concorrente.
// Retorna erro para que o handler HTTP possa responder 500 se falhar.
func publicar(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey, routingKey string, body interface{}) error {
	bodyByte, err := seguranca.CriarPacote(body, NomeServico, chavePrivada)
	if err != nil {
		log.Printf("[ERRO-MS-PRINCIPAL] Não foi possível criar o pacote para %s: %v\n", routingKey, err)
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	publishMu.Lock()
	defer publishMu.Unlock()

	err = publishCh.PublishWithContext(ctx,
		NomeExchange, // exchange
		routingKey,   // routing key
		false,        // mandatory
		false,        // immediate
		amqp.Publishing{
			ContentType: "application/json",
			Body:        bodyByte,
		},
	)
	if err != nil {
		log.Printf("[ERRO-MS-PRINCIPAL] Falha ao publicar %s: %v\n", routingKey, err)
		return err
	}

	log.Printf("[INFO-MS-PRINCIPAL] Pacote publicado para %s\n", routingKey)
	return nil
}

func pagamentoCriado(payload json.RawMessage) {
	var ev struct {
		PedidoID    int    `json:"pedido_id"`
		UrlCheckout string `json:"url_checkout"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
		return
	}
	// A situação do pedido não muda aqui: segue ESTOQUE_DISPONIVEL
	pedidoHub.broadcast(PayloadEvento{
		Tipo:        "pagamento.criado",
		PedidoID:    ev.PedidoID,
		Situacao:    "ESTOQUE_DISPONIVEL",
		UrlCheckout: ev.UrlCheckout,
	})
}

// Recebe promocao.gerada do MS Promoções e repassa aos assinantes (Subscription de promoções).
func promocaoGerada(payload json.RawMessage) {
	var promocao PromocaoGerada

	err := json.Unmarshal(payload, &promocao)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload de promocao.gerada")
	if err != nil {
		return
	}

	log.Printf("[INFO-MS-PRINCIPAL] Promoção recebida: %s - %d%% (categoria %s)\n", promocao.Produto, promocao.Desconto, promocao.Categoria)
	promoHub.broadcast(promocao)
}
