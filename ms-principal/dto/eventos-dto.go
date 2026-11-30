package dto

// EventoPedido é o evento de mudança de situação de um pedido, entregue pelo hub
// às Subscriptions (pedidoAtualizado).
type EventoPedido struct {
	Tipo        string `json:"tipo"`
	PedidoID    int    `json:"pedido_id"`
	Situacao    string `json:"situacao"`
	UrlCheckout string `json:"url_checkout,omitempty"`
}

// PromocaoGerada é o payload do evento promocao.gerada publicado pelo MS Promoções.
type PromocaoGerada struct {
	Produto   string `json:"Produto"`
	Desconto  int    `json:"Desconto"`
	Categoria string `json:"Categoria"`
}

const (
	AcaoCadastrarInteresse = "CADASTRAR"
	AcaoCancelarInteresse  = "CANCELAR"
)

// InteresseDTO é o payload do evento interesse.promocao.
// Acao é "CADASTRAR" ou "CANCELAR"; no cancelamento, Categorias é ignorado.
type InteresseDTO struct {
	Email      string   `json:"email" binding:"required,email"`
	Categorias []string `json:"categorias"`
	Acao       string   `json:"acao"`
}
