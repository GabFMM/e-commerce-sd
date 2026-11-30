package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Hub de SSE: cada conexão aberta no /api/eventos recebe o seu próprio canal,
// e todo evento publicado via broadcast() é entregue a TODAS as conexões.
// (PayloadEvento está definido no main.go, mesmo package.)
type hub struct {
	mu   sync.RWMutex
	subs map[chan PayloadEvento]struct{}
}

var sseHub = &hub{
	subs: make(map[chan PayloadEvento]struct{}),
}

// Registra uma nova conexão SSE e devolve o canal dela.
func (h *hub) subscribe() chan PayloadEvento {
	ch := make(chan PayloadEvento, 20)

	h.mu.Lock()
	h.subs[ch] = struct{}{}
	total := len(h.subs)
	h.mu.Unlock()

	log.Printf("[SSE] Cliente conectado. Conexões abertas: %d\n", total)
	return ch
}

// Remove a conexão (chamado quando o navegador fecha a aba/conexão).
func (h *hub) unsubscribe(ch chan PayloadEvento) {
	h.mu.Lock()
	delete(h.subs, ch)
	total := len(h.subs)
	h.mu.Unlock()

	log.Printf("[SSE] Cliente desconectado. Conexões abertas: %d\n", total)
}

// Entrega o evento a todas as conexões abertas, sem nunca bloquear:
// se o buffer de um cliente lento estiver cheio, o evento é descartado só para ele.
func (h *hub) broadcast(ev PayloadEvento) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if len(h.subs) == 0 {
		log.Printf("[SSE] Nenhum cliente conectado. Evento '%s' do pedido %d descartado.\n", ev.Tipo, ev.PedidoID)
		return
	}

	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
			log.Printf("[SSE] Buffer cheio para um cliente. Evento '%s' do pedido %d descartado para ele.\n", ev.Tipo, ev.PedidoID)
		}
	}
}

// Handler do GET /api/eventos
func streamEventos(c *gin.Context) {
	w := c.Writer
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")

	// Garante que o writer suporte flush
	flusher, ok := w.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"erro": "Streaming não suportado"})
		return
	}

	ch := sseHub.subscribe()
	defer sseHub.unsubscribe(ch)

	// Flush inicial obrigatório para o teste validar o onopen/conexão
	fmt.Fprint(w, ": conectado\n\n")
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	notify := c.Request.Context().Done()

	for {
		select {
		case <-notify:
			return
		case ev := <-ch:
			// Serializa o evento manualmente para garantir o formato exato data: {...}\n\n
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
