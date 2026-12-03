package main

import (
	"log"
	"sync"
)

// Hub de eventos de pedidos: cada assinatura GraphQL recebe o seu próprio canal,
// e todo evento publicado via broadcast() é entregue a TODAS as conexões.
// (PayloadEvento está definido no main.go, mesmo package.)
type pedidosHub struct {
	mu   sync.RWMutex
	subs map[chan PayloadEvento]struct{}
}

var pedidoHub = &pedidosHub{
	subs: make(map[chan PayloadEvento]struct{}),
}

// Registra uma nova assinatura (Subscription pedidoAtualizado) e devolve o canal dela.
func (h *pedidosHub) subscribe() chan PayloadEvento {
	ch := make(chan PayloadEvento, 20)

	h.mu.Lock()
	h.subs[ch] = struct{}{}
	total := len(h.subs)
	h.mu.Unlock()

	log.Printf("[PEDIDOS-HUB] Cliente conectado. Conexões abertas: %d\n", total)
	return ch
}

// Remove a assinatura (chamado quando o navegador fecha a aba/conexão WebSocket).
func (h *pedidosHub) unsubscribe(ch chan PayloadEvento) {
	h.mu.Lock()
	delete(h.subs, ch)
	total := len(h.subs)
	h.mu.Unlock()

	log.Printf("[PEDIDOS-HUB] Cliente desconectado. Conexões abertas: %d\n", total)
}

// Entrega o evento a todas as conexões abertas, sem nunca bloquear:
// se o buffer de um cliente lento estiver cheio, o evento é descartado só para ele.
func (h *pedidosHub) broadcast(ev PayloadEvento) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if len(h.subs) == 0 {
		log.Printf("[PEDIDOS-HUB] Nenhum cliente conectado. Evento '%s' do pedido %d descartado.\n", ev.Tipo, ev.PedidoID)
		return
	}

	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
			log.Printf("[PEDIDOS-HUB] Buffer cheio para um cliente. Evento '%s' do pedido %d descartado para ele.\n", ev.Tipo, ev.PedidoID)
		}
	}
}
