package main

import (
	"log"
	"sync"

	"e-commerce-sd/ms-principal/dto"
)

// PromocaoGerada é o payload do evento promocao.gerada publicado pelo MS Promoções.
// Definido em ms-principal/dto para os resolvers (package graph) poderem usá-lo.
type PromocaoGerada = dto.PromocaoGerada

// Hub de promoções: cada assinante recebe seu próprio canal e todo evento
// publicado via broadcast() é entregue a TODOS. O filtro por categoria de
// interesse é feito por quem assina (resolver da GraphQL Subscription).
type promocoesHub struct {
	mu   sync.RWMutex
	subs map[chan PromocaoGerada]struct{}
}

var promoHub = &promocoesHub{
	subs: make(map[chan PromocaoGerada]struct{}),
}

func (h *promocoesHub) subscribe() chan PromocaoGerada {
	ch := make(chan PromocaoGerada, 20)

	h.mu.Lock()
	h.subs[ch] = struct{}{}
	total := len(h.subs)
	h.mu.Unlock()

	log.Printf("[PROMOCOES-HUB] Assinante conectado. Assinantes: %d\n", total)
	return ch
}

func (h *promocoesHub) unsubscribe(ch chan PromocaoGerada) {
	h.mu.Lock()
	delete(h.subs, ch)
	total := len(h.subs)
	h.mu.Unlock()

	log.Printf("[PROMOCOES-HUB] Assinante desconectado. Assinantes: %d\n", total)
}

// Nunca bloqueia: se o buffer de um assinante lento estiver cheio, o evento é descartado só para ele.
func (h *promocoesHub) broadcast(p PromocaoGerada) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if len(h.subs) == 0 {
		log.Printf("[PROMOCOES-HUB] Nenhum assinante. Promoção de %s (categoria %s) descartada.\n", p.Produto, p.Categoria)
		return
	}

	for ch := range h.subs {
		select {
		case ch <- p:
		default:
			log.Printf("[PROMOCOES-HUB] Buffer cheio para um assinante. Promoção de %s descartada para ele.\n", p.Produto)
		}
	}
}
