package graph

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"e-commerce-sd/ms-principal/dto"
	"e-commerce-sd/ms-principal/graph/model"
)

// Este arquivo NÃO é gerado pelo gqlgen: guarda a lógica chamada pelos resolvers
// de Subscription e das mutations de interesse, para que o `gqlgen generate`
// nunca mexa nela.

var categoriasValidas = map[string]bool{"A": true, "B": true, "C": true}

// normalizarCategorias coloca em maiúsculas, tira duplicadas e rejeita as inválidas.
func normalizarCategorias(categorias []string) ([]string, error) {
	vistas := map[string]bool{}
	resultado := make([]string, 0, len(categorias))

	for _, cat := range categorias {
		c := strings.ToUpper(strings.TrimSpace(cat))
		if !categoriasValidas[c] {
			return nil, errors.New("categoria inválida: " + cat + " (use A, B ou C)")
		}
		if !vistas[c] {
			vistas[c] = true
			resultado = append(resultado, c)
		}
	}
	return resultado, nil
}

func normalizarEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", errors.New("e-mail inválido")
	}
	return email, nil
}

// assinarPedidos liga o hub de pedidos (pedidos_hub.go) à Subscription pedidoAtualizado.
func (r *Resolver) assinarPedidos(ctx context.Context) (<-chan *model.PedidoAtualizado, error) {
	if r.AssinarPedidos == nil {
		return nil, errors.New("assinatura de pedidos não configurada")
	}

	origem, cancelar := r.AssinarPedidos()
	saida := make(chan *model.PedidoAtualizado, 20)

	go func() {
		defer cancelar()
		defer close(saida)

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-origem:
				if !ok {
					return
				}

				atualizado := &model.PedidoAtualizado{
					Tipo:     ev.Tipo,
					PedidoID: int32(ev.PedidoID),
					Situacao: model.Situacao(ev.Situacao),
				}
				if ev.UrlCheckout != "" {
					url := ev.UrlCheckout
					atualizado.URLCheckout = &url
				}

				select {
				case saida <- atualizado:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return saida, nil
}

// assinarPromocoes liga o promoHub (promocoes_hub.go) à Subscription promocaoGerada,
// entregando só as promoções das categorias pedidas (lista vazia = todas).
func (r *Resolver) assinarPromocoes(ctx context.Context, categorias []string) (<-chan *model.PromocaoGerada, error) {
	if r.AssinarPromocoes == nil {
		return nil, errors.New("assinatura de promoções não configurada")
	}

	normalizadas, err := normalizarCategorias(categorias)
	if err != nil {
		return nil, err
	}

	filtro := make(map[string]bool, len(normalizadas))
	for _, c := range normalizadas {
		filtro[c] = true
	}

	origem, cancelar := r.AssinarPromocoes()
	saida := make(chan *model.PromocaoGerada, 20)

	go func() {
		defer cancelar()
		defer close(saida)

		for {
			select {
			case <-ctx.Done():
				return
			case p, ok := <-origem:
				if !ok {
					return
				}

				if len(filtro) > 0 && !filtro[strings.ToUpper(p.Categoria)] {
					continue
				}

				promocao := &model.PromocaoGerada{
					Produto:   p.Produto,
					Desconto:  int32(p.Desconto),
					Categoria: p.Categoria,
				}

				select {
				case saida <- promocao:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return saida, nil
}

// registrarInteresse valida e publica interesse.promocao com acao CADASTRAR.
func (r *Resolver) registrarInteresse(email string, categorias []string) error {
	if r.PublicarInteresse == nil {
		return errors.New("publicador do evento interesse.promocao não configurado")
	}

	emailNorm, err := normalizarEmail(email)
	if err != nil {
		return err
	}

	cats, err := normalizarCategorias(categorias)
	if err != nil {
		return err
	}
	if len(cats) == 0 {
		return errors.New("informe ao menos uma categoria (A, B ou C)")
	}

	return r.PublicarInteresse(dto.InteresseDTO{
		Email:      emailNorm,
		Categorias: cats,
		Acao:       dto.AcaoCadastrarInteresse,
	})
}

// cancelarInteresse valida e publica interesse.promocao com acao CANCELAR.
func (r *Resolver) cancelarInteresse(email string) error {
	if r.PublicarInteresse == nil {
		return errors.New("publicador do evento interesse.promocao não configurado")
	}

	emailNorm, err := normalizarEmail(email)
	if err != nil {
		return err
	}

	return r.PublicarInteresse(dto.InteresseDTO{
		Email: emailNorm,
		Acao:  dto.AcaoCancelarInteresse,
	})
}
