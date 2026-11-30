#!/usr/bin/env bash
# =============================================================================
# Script de testes da API do E-commerce (MS Principal / GraphQL + Pagamento)
#
# Uso:
#   ./teste.sh
#
# Requisitos: bash, curl.
# Suba antes: RabbitMQ + MS Principal + MS Estoque (+ MS Pagamento p/ webhook).
#
# Variáveis opcionais:
#   BASE_URL       URL base da API            (padrão: http://localhost:8080/api)
#   PAGAMENTO_URL  URL do MS Pagamento        (padrão: http://localhost:8083)
#   PRODUTO_ID     id de produto existente    (padrão: 1)
#   PRODUTO_ID_2   outro id de produto        (padrão: 2)
#   ORIGIN         origem do frontend p/ CORS (padrão: http://localhost:4200)
# =============================================================================
PAGAMENTO_URL="${PAGAMENTO_URL:-http://localhost:8083}"
BASE_URL="${BASE_URL:-http://localhost:8080/api}"
GRAPHQL_URL="${GRAPHQL_URL:-$BASE_URL/graphql}"
PRODUTO_ID="${PRODUTO_ID:-1}"
PRODUTO_ID_2="${PRODUTO_ID_2:-2}"
ORIGIN="${ORIGIN:-http://localhost:4200}"

# ---------- cores (só se for terminal) ----------
if [ -t 1 ]; then
  G=$'\e[32m'; R=$'\e[31m'; Y=$'\e[33m'; B=$'\e[1m'; N=$'\e[0m'
else
  G=""; R=""; Y=""; B=""; N=""
fi

PASS=0
FAIL=0
STATUS=""
BODY=""
PIDS=()
TMP="$(mktemp -d)"

cleanup() {
  for p in "${PIDS[@]}"; do kill "$p" 2>/dev/null; done
  rm -rf "$TMP"
}
trap cleanup EXIT

# ---------- helpers ----------
secao() { printf "\n%s== %s ==%s\n" "$B" "$1" "$N"; }
ok()    { PASS=$((PASS+1)); printf "  %s[OK]%s   %s\n" "$G" "$N" "$1"; }
fail()  { FAIL=$((FAIL+1)); printf "  %s[FALHA]%s %s\n" "$R" "$N" "$1"; }
info()  { printf "  %s[info]%s %s\n" "$Y" "$N" "$1"; }

# gql CORPO_JSON -> preenche STATUS e BODY contra POST /api/graphql
gql() {
  local out
  out=$(curl -s -m 10 -w $'\n%{http_code}' -X POST \
    -H "Content-Type: application/json" -d "$1" "$GRAPHQL_URL")
  STATUS="${out##*$'\n'}"
  BODY="${out%$'\n'*}"
}

# check_status "descrição" ESPERADO [ESPERADO2 ...]
check_status() {
  local desc="$1"; shift
  local esperado
  for esperado in "$@"; do
    if [ "$STATUS" = "$esperado" ]; then
      ok "$desc (HTTP $STATUS)"
      return 0
    fi
  done
  fail "$desc — esperado HTTP $*, recebido $STATUS | corpo: ${BODY:0:160}"
  return 1
}

# check_body_contains "descrição" "trecho"
check_body_contains() {
  local compacto="${BODY// /}"
  if [[ "$compacto" == *"$2"* ]]; then
    ok "$1"
  else
    fail "$1 — corpo não contém '$2' | corpo: ${BODY:0:160}"
  fi
}

# check_gql_ok "descrição"
check_gql_ok() {
  if [ "$STATUS" != "200" ]; then
    fail "$1 — esperado HTTP 200, recebido $STATUS | corpo: ${BODY:0:160}"
    return 1
  fi
  if [[ "$BODY" == *'"errors":'* ]]; then
    fail "$1 — retornou erro GraphQL | corpo: ${BODY:0:160}"
    return 1
  fi
  ok "$1"
}

# check_gql_err "descrição"
check_gql_err() {
  if [[ "$BODY" == *'"errors":'* ]] || [ "$STATUS" = "400" ] || [ "$STATUS" = "422" ]; then
    ok "$1"
  else
    fail "$1 — esperado erro GraphQL/400, recebido HTTP $STATUS | corpo: ${BODY:0:160}"
  fi
}

# extrai o maior "id" numérico presente na resposta de pedidos
extrair_ultimo_id() {
  printf "%s" "$BODY" | grep -oE '"id":[0-9]+' | sed 's/"id"://' | sort -n | tail -1
}

# =============================================================================
secao "0. Pré-checagem"
# =============================================================================
gql '{"query":"{ produtos { id } }"}'
if [ "$STATUS" = "000" ]; then
  printf "%s[ERRO]%s Não consegui conectar em %s. O MS Principal está rodando?\n" "$R" "$N" "$GRAPHQL_URL"
  exit 2
fi
ok "MS Principal respondendo em $GRAPHQL_URL"

# =============================================================================
secao "1. CORS (preflight do navegador)"
# =============================================================================
HDRS=$(curl -s -m 10 -D - -o /dev/null -X OPTIONS "$GRAPHQL_URL" \
  -H "Origin: $ORIGIN" \
  -H "Access-Control-Request-Method: POST" \
  -H "Access-Control-Request-Headers: content-type" | tr -d '\r')

PF_STATUS=$(printf "%s" "$HDRS" | head -1 | awk '{print $2}')
if [ "$PF_STATUS" = "204" ] || [ "$PF_STATUS" = "200" ]; then
  ok "Preflight OPTIONS /api/graphql (HTTP $PF_STATUS)"
else
  fail "Preflight OPTIONS /api/graphql — HTTP $PF_STATUS"
fi

if printf "%s" "$HDRS" | grep -qi "^access-control-allow-origin: *$ORIGIN"; then
  ok "Access-Control-Allow-Origin liberou $ORIGIN"
else
  fail "Access-Control-Allow-Origin não liberou $ORIGIN (ajuste AllowOrigins no main.go)"
fi

# =============================================================================
secao "2. Produtos (Query GraphQL)"
# =============================================================================
gql '{"query":"{ produtos { id nome categoria quantidadeDisponivel } }"}'
check_gql_ok "Query produtos (todos)"
check_body_contains "Resposta contém lista de produtos" '"produtos":['

gql "{\"query\":\"query(\$ids:[Int!]){ produtos(ids:\$ids) { id nome } }\",\"variables\":{\"ids\":[$PRODUTO_ID]}}"
check_gql_ok "Query produtos filtrando por ids"

# =============================================================================
secao "3. Criação de pedidos: casos inválidos"
# =============================================================================
gql '{"query":"mutation { criarPedido(request: { itens: [] }) }"}'
check_gql_err "Pedido sem itens"

gql '{"query":"mutation { criarPedido(request: {}) }"}'
check_gql_err "Request sem o campo itens"

gql '{"query":"mutation { criarPedido'
check_gql_err "JSON malformado"

gql "{\"query\":\"mutation { criarPedido(request: { itens: [{ produtoId: $PRODUTO_ID, quantidade: 0 }] }) }\"}"
check_gql_err "Quantidade 0"

gql "{\"query\":\"mutation { criarPedido(request: { itens: [{ produtoId: $PRODUTO_ID, quantidade: -1 }] }) }\"}"
check_gql_err "Quantidade negativa"

gql '{"query":"mutation { criarPedido(request: { itens: [{ produtoId: 999999, quantidade: 1 }] }) }"}'
check_gql_err "Produto inexistente"

gql "{\"query\":\"mutation { criarPedido(request: { itens: [{ produtoId: $PRODUTO_ID, quantidade: 1 }, { produtoId: $PRODUTO_ID, quantidade: 1 }] }) }\"}"
check_gql_err "Item duplicado no mesmo pedido"

# =============================================================================
secao "4. Criação e consulta de pedidos"
# =============================================================================
gql "{\"query\":\"mutation { criarPedido(request: { itens: [{ produtoId: $PRODUTO_ID, quantidade: 1 }, { produtoId: $PRODUTO_ID_2, quantidade: 1 }] }) }\"}"
check_gql_ok "Mutation criarPedido (2 itens)"
check_body_contains "criarPedido retornou true" '"criarPedido":true'

gql '{"query":"{ pedidos { id situacao produtos { produtoId quantidade } } }"}'
check_gql_ok "Query pedidos"
check_body_contains "Resposta contém lista de pedidos" '"pedidos":['
PEDIDO_ID="$(extrair_ultimo_id)"
if [ -n "$PEDIDO_ID" ]; then
  ok "Último pedido encontrado com id $PEDIDO_ID"
else
  fail "Não consegui extrair nenhum id de pedido"
fi

# =============================================================================
secao "5. Subscriptions WebSocket (info)"
# =============================================================================
info "Subscriptions (pedidoAtualizado e promocaoGerada) usam WebSocket em ws://localhost:8080/api/graphql."
info "Valide em tempo real pelo frontend Angular ou cliente graphql-ws."

# =============================================================================
secao "6. Pagamento (webhook REST)"
# =============================================================================
webhook() {
  local out
  out=$(curl -s -m 10 -w $'\n%{http_code}' -X POST \
    -H "Content-Type: application/json" -d "$1" "$PAGAMENTO_URL/webhook/pagamento")
  STATUS="${out##*$'\n'}"
  BODY="${out%$'\n'*}"
}

webhook '{"pedido_id":1}'
check_status "Webhook sem status" 400
webhook '{"pedido_id":1,"status":"TALVEZ"}'
check_status "Webhook com status inválido" 400
webhook '{"pedido_id":999999,"status":"APROVADO"}'
check_status "Webhook de pedido sem cobrança pendente" 404

# =============================================================================
secao "7. Exclusão de pedidos"
# =============================================================================
gql "{\"query\":\"mutation { criarPedido(request: { itens: [{ produtoId: $PRODUTO_ID, quantidade: 1 }] }) }\"}"
check_gql_ok "Cria pedido para excluir"

gql '{"query":"{ pedidos { id } }"}'
DEL_ID="$(extrair_ultimo_id)"

if [ -n "$DEL_ID" ]; then
  gql "{\"query\":\"mutation { removerPedido(request: { id: $DEL_ID }) }\"}"
  check_gql_ok "Mutation removerPedido (id $DEL_ID)"
  check_body_contains "removerPedido retornou true" '"removerPedido":true'

  gql "{\"query\":\"mutation { removerPedido(request: { id: $DEL_ID }) }\"}"
  check_gql_err "Excluir de novo retorna erro"
fi

gql '{"query":"mutation { removerPedido(request: { id: 999999 }) }"}'
check_gql_err "removerPedido (inexistente)"

# =============================================================================
secao "8. Promoções (interesse via GraphQL)"
# =============================================================================
EMAIL="yagoribeiro@alunos.utfpr.edu.br"

gql "{\"query\":\"mutation { registrarInteresse(email: \\\"$EMAIL\\\", categorias: [\\\"A\\\", \\\"C\\\"]) }\"}"
check_gql_ok "Cadastrar interesse válido"
check_body_contains "registrarInteresse retornou true" '"registrarInteresse":true'

gql "{\"query\":\"mutation { registrarInteresse(email: \\\"$EMAIL\\\", categorias: [\\\"b\\\"]) }\"}"
check_gql_ok "Acrescentar categoria em minúscula ao mesmo e-mail"

gql '{"query":"mutation { registrarInteresse(email: \"nao-e-um-email\", categorias: [\"A\"]) }"}'
check_gql_err "E-mail inválido"

gql "{\"query\":\"mutation { cancelarInteresse(email: \\\"$EMAIL\\\") }\"}"
check_gql_ok "Cancelar interesse"
check_body_contains "cancelarInteresse retornou true" '"cancelarInteresse":true'

gql '{"query":"mutation { cancelarInteresse(email: \"\") }"}'
check_gql_err "Cancelar sem informar e-mail"

info "Confira no log do MS Promoções as linhas [INFO-PROMOCOES] 'Interesse registrado' e 'Interesse removido' para $EMAIL"

# =============================================================================
secao "Resumo"
# =============================================================================
TOTAL=$((PASS+FAIL))
printf "  Total: %d | %sOK: %d%s | %sFalhas: %d%s\n\n" "$TOTAL" "$G" "$PASS" "$N" "$R" "$FAIL" "$N"

[ "$FAIL" -eq 0 ] && exit 0 || exit 1
