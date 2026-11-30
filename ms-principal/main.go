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

	gqlhandler "github.com/99designs/gqlgen/graphql/handler"
	"github.com/gin-gonic/gin"
	amqp "github.com/rabbitmq/amqp091-go"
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

type PayloadEvento struct {
	Tipo        string `json:"tipo"`
	PedidoID    int    `json:"pedido_id"`
	Situacao    string `json:"situacao"`
	UrlCheckout string `json:"url_checkout,omitempty"`
}

type InteresseDTO struct {
	Email      string   `json:"email" binding:"required,email"`
	Categorias []string `json:"categorias"`
	Acao       string   `json:"acao"` // "CADASTRAR" ou "CANCELAR"
}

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
	}

	graphqlServer := gqlhandler.NewDefaultServer(
		graph.NewExecutableSchema(graph.Config{Resolvers: graphqlResolver}),
	)

	api.POST("/graphql", gin.WrapH(graphqlServer))

	{
		api.GET("/eventos", streamEventos)

		api.POST("/promocoes/interesse", func(c *gin.Context) {
			var req InteresseDTO
			if err := c.ShouldBindJSON(&req); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"erro": err.Error()})
				return
			}

			req.Acao = "CADASTRAR"
			err := publicar(publishCh, chavePrivada, "interesse.promocao", req)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"erro": "falha ao registrar interesse"})
				return
			}

			c.JSON(http.StatusCreated, gin.H{"mensagem": "Solicitação de interesse enviada"})
		})

		api.DELETE("/promocoes/interesse", func(c *gin.Context) {
			email := c.Query("email")
			if email == "" {
				c.JSON(http.StatusBadRequest, gin.H{"erro": "informe o e-mail via ?email="})
				return
			}

			req := InteresseDTO{
				Email: email,
				Acao:  "CANCELAR",
			}

			err := publicar(publishCh, chavePrivada, "interesse.promocao", req)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"erro": "falha ao cancelar interesse"})
				return
			}

			c.JSON(http.StatusOK, gin.H{"mensagem": "Solicitação de cancelamento enviada"})
		})
	}

	return r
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

func notificarSSE(tipo string, pedidoID int, situacao string) {
	sseHub.broadcast(PayloadEvento{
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
	notificarSSE("pagamento.aprovado", pedidoDTO.Id, "PAGAMENTO_APROVADO")
}

func pagamentoRecusado(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey, payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "PAGAMENTO_RECUSADO")
	notificarSSE("pagamento.recusado", pedidoDTO.Id, "PAGAMENTO_RECUSADO")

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
	notificarSSE("pedido.enviado", pedidoDTO.Id, "ENVIADO")
}

func estoqueOk(payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "ESTOQUE_DISPONIVEL")
	notificarSSE("pedido.estoque_ok", pedidoDTO.Id, "ESTOQUE_DISPONIVEL")
}

func estoqueIndisponivel(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey, payload json.RawMessage) {
	var pedidoDTO dto.PedidoDTO

	err := json.Unmarshal(payload, &pedidoDTO)
	printOnError(err, "[ERRO-MS-PRINCIPAL] Não foi possível desserializar payload recebido")
	if err != nil {
		return
	}

	service.AtualizarSituacaoPedido(pedidoDTO, "ESTOQUE_INDISPONIVEL")
	notificarSSE("estoque.indisponivel", pedidoDTO.Id, "ESTOQUE_INDISPONIVEL")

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
	sseHub.broadcast(PayloadEvento{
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
