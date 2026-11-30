package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"

	"e-commerce-sd/ms-promocoes/service"
	"e-commerce-sd/seguranca"

	amqp "github.com/rabbitmq/amqp091-go"
)

const NomeExchange = "Promoções"

// Exchange direct usada pelos demais serviços; o MS Principal consome dela o evento promocao.gerada
const NomeExchangeECommerce = "eCommerce"
const RoutingKeyPromocaoGerada = "promocao.gerada"
const NomeServico = "promocoes"

var Produtos = map[string]string{
	"Notebook":   "A",
	"Mouse":      "B",
	"Teclado":    "B",
	"Monitor":    "A",
	"Webcam":     "C",
	"Headset":    "C",
	"Impressora": "A",
	"Cabo HDMI":  "B",
}

type PromocaoGerada struct {
	Produto   string `json:"Produto"`
	Desconto  int    `json:"Desconto"`
	Categoria string `json:"Categoria"`
}

const (
	AcaoCadastrar = "CADASTRAR"
	AcaoCancelar  = "CANCELAR"
)

type RequisicaoInteresse struct {
	Email      string   `json:"email"`
	Categorias []string `json:"categorias"`
	Acao       string   `json:"acao"` // "CADASTRAR" (padrão, se vazio) ou "CANCELAR"
}

func failOnError(err error, msg string) {
	if err != nil {
		log.Panicf("%s: %s", msg, err)
	}
}

func publicar(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey, exchange, routingKey string, body PromocaoGerada) {
	pacotesBytes, err := seguranca.CriarPacote(body, NomeServico, chavePrivada)
	if err != nil {
		log.Printf(" [ERRO] falha ao criar pacote assinado: %v no serviço %s", err, NomeServico)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()

	err = publishCh.PublishWithContext(
		ctx,
		exchange,
		routingKey,
		false,
		false,
		amqp.Publishing{
			ContentType: "application/json",
			Body:        pacotesBytes,
		},
	)

	if err != nil {
		log.Printf(" [ERRO] Falha ao publicar %s: %v", routingKey, err)
		return
	}

	log.Printf(" [LOG] Publicado %s na exchange %s (produto %s)", routingKey, exchange, body.Produto)
}

func sortearCategoria() string {
	var sorteado int = rand.Int() % 3
	switch sorteado {
	case 0:
		return "A"
	case 1:
		return "B"
	case 2:
		return "C"
	default:
		return "A"
	}
}

func sortearPromocao() PromocaoGerada {
	categoria := sortearCategoria()

	var produtosDaCategoria []string
	for produto, categ := range Produtos {
		if categ == categoria {
			produtosDaCategoria = append(produtosDaCategoria, produto)
		}
	}

	indiceProduto := rand.Intn(len(produtosDaCategoria))
	produtoSorteado := produtosDaCategoria[indiceProduto]
	descontoSorteado := (rand.Intn(9) * 5) + 10

	return PromocaoGerada{
		Produto:   produtoSorteado,
		Desconto:  descontoSorteado,
		Categoria: categoria,
	}
}

// rodarLoopDePromocoes sorteia uma promoção e a publica no RabbitMQ.
// Não envia e-mail: quem entrega ao cliente é o MS Principal (GraphQL Subscription),
// ao consumir o evento promocao.gerada.
func rodarLoopDePromocoes(publishCh *amqp.Channel, chavePrivada ed25519.PrivateKey) {
	for {
		promGer := sortearPromocao()

		// 1. Exchange "Promoções" (topic): filas Q1/Q2 por categoria, lidas pelo app consumidor/
		publicar(publishCh, chavePrivada, NomeExchange, "promocao.categoria."+promGer.Categoria, promGer)

		// 2. Exchange "eCommerce": evento promocao.gerada, consumido pelo MS Principal
		publicar(publishCh, chavePrivada, NomeExchangeECommerce, RoutingKeyPromocaoGerada, promGer)

		tempoEspera := rand.Intn(16) + 5
		log.Printf(" [*] Próxima promoção em %d segundos...", tempoEspera)
		time.Sleep(time.Second * time.Duration(tempoEspera))
	}
}

func extrairInteresse(body []byte) (RequisicaoInteresse, error) {
	var req RequisicaoInteresse

	var envelope struct {
		Conteudo json.RawMessage `json:"conteudo"`
		Payload  json.RawMessage `json:"payload"`
		Dados    json.RawMessage `json:"dados"`
		Data     json.RawMessage `json:"data"`
		Body     json.RawMessage `json:"body"`
	}

	if err := json.Unmarshal(body, &envelope); err == nil {
		campos := []json.RawMessage{envelope.Conteudo, envelope.Payload, envelope.Dados, envelope.Data, envelope.Body}
		for _, raw := range campos {
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err == nil && req.Email != "" {
					return req, nil
				}
				var strPayload string
				if err := json.Unmarshal(raw, &strPayload); err == nil {
					if err := json.Unmarshal([]byte(strPayload), &req); err == nil && req.Email != "" {
						return req, nil
					}
				}
			}
		}
	}

	if err := json.Unmarshal(body, &req); err == nil && req.Email != "" {
		return req, nil
	}

	return req, fmt.Errorf("impossível extrair interesse de: %s", string(body))
}

// Consumidor para registrar os e-mails e categorias no PostgreSQL vindos do MS Principal
func iniciarConsumidorDeInteresses(ch *amqp.Channel) {
	const exchangePrincipal = "eCommerce"

	err := ch.ExchangeDeclare(
		exchangePrincipal,
		"direct",
		true,
		false,
		false,
		false,
		nil,
	)
	failOnError(err, "Erro ao declarar exchange eCommerce")

	q, err := ch.QueueDeclare(
		"promocoes",
		true,
		false,
		false,
		false,
		nil,
	)
	failOnError(err, "Erro ao declarar fila de cadastro de interesses")

	err = ch.QueueBind(
		q.Name,
		"interesse.promocao",
		exchangePrincipal,
		false,
		nil,
	)
	failOnError(err, "Erro ao vincular fila de interesses à exchange eCommerce")

	msgs, err := ch.Consume(
		q.Name,
		"",
		true,
		false,
		false,
		false,
		nil,
	)
	failOnError(err, "Erro ao iniciar consumidor de interesses")

	go func() {
		for d := range msgs {
			req, err := extrairInteresse(d.Body)
			if err != nil {
				log.Printf(" [ERRO CONSUMIDOR INTERESSE] %v", err)
				continue
			}

			switch strings.ToUpper(strings.TrimSpace(req.Acao)) {
			case AcaoCancelar:
				if err := service.RemoverInteresse(req.Email); err != nil {
					log.Printf(" [ERRO BD] Falha ao cancelar interesse: %v", err)
				} else {
					log.Printf(" [INTERESSE CANCELADO] Email: %s", req.Email)
				}
			case AcaoCadastrar, "":
				if err := service.CadastrarInteresse(req.Email, req.Categorias); err != nil {
					log.Printf(" [ERRO BD] Falha ao registrar interesse: %v", err)
				} else {
					log.Printf(" [INTERESSE REGISTRADO] Email: %s | Categorias: %v", req.Email, req.Categorias)
				}
			default:
				log.Printf(" [ERRO CONSUMIDOR INTERESSE] Ação desconhecida %q para %s", req.Acao, req.Email)
			}
		}
	}()
}

func main() {
	conn, err := amqp.Dial("amqp://guest:guest@localhost:5672/")
	failOnError(err, "Erro ao conectar ao RabbitMQ")
	defer conn.Close()

	publishCh, err := conn.Channel()
	failOnError(err, "Erro ao abrir channel de publicação")
	defer publishCh.Close()

	consumeCh, err := conn.Channel()
	failOnError(err, "Erro ao abrir channel de consumo")
	defer consumeCh.Close()

	chavePrivada, err := seguranca.CarregarChavePrivada("ms-promocoes/.chaves/promocoes_private.pem")
	failOnError(err, "Erro ao carregar chave privada do MS Promocoes")

	// Mantém ativo apenas o consumidor de novos cadastros de interesse do frontend
	iniciarConsumidorDeInteresses(consumeCh)

	var wg sync.WaitGroup
	wg.Add(1)

	go func() {
		defer wg.Done()
		rodarLoopDePromocoes(publishCh, chavePrivada)
	}()

	log.Printf(" [*] MS Promocoes rodando. Pressione CTRL+C para sair.")
	wg.Wait()
}
