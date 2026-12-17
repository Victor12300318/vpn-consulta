package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// elevenFalsa sobe um monitor falso da ElevenLabs. responde decide o que fazer
// depois de receber o comando.
func elevenFalsa(t *testing.T, responde func(c *websocket.Conn)) (wsBase string, recebido chan string) {
	t.Helper()
	recebido = make(chan string, 1)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/convai/conversations/conv_abc123/monitor" || r.Header.Get("xi-api-key") != "sk_teste" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, data, err := c.ReadMessage()
		if err != nil {
			return
		}
		recebido <- string(data)
		responde(c)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), recebido
}

func TestInjectEntregue(t *testing.T) {
	JanelaRecusa = 100 * time.Millisecond
	base, recebido := elevenFalsa(t, func(c *websocket.Conn) {
		c.WriteMessage(websocket.TextMessage, []byte(`{"type":"agent_response"}`))
		c.ReadMessage() // espera o fechamento do cliente
	})
	err := InjectContextualUpdate(context.Background(), base, "sk_teste", "conv_abc123", "Cliente ELEGÍVEL.")
	if err != nil {
		t.Fatalf("erro: %v", err)
	}
	var cmd struct {
		CommandType string            `json:"command_type"`
		Parameters  map[string]string `json:"parameters"`
	}
	json.Unmarshal([]byte(<-recebido), &cmd)
	if cmd.CommandType != "contextual_update" || cmd.Parameters["contextual_update"] != "Cliente ELEGÍVEL." {
		t.Errorf("comando recebido = %+v", cmd)
	}
}

func TestInjectRecusado(t *testing.T) {
	JanelaRecusa = time.Second
	base, _ := elevenFalsa(t, func(c *websocket.Conn) {
		c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "Monitoring is not enabled for this agent"))
	})
	err := InjectContextualUpdate(context.Background(), base, "sk_teste", "conv_abc123", "x")
	if err == nil || !strings.Contains(err.Error(), "Monitoramento desativado") {
		t.Fatalf("erro = %v, quer monitoramento desativado", err)
	}
}

func TestInjectChaveErrada(t *testing.T) {
	base, _ := elevenFalsa(t, func(c *websocket.Conn) {})
	err := InjectContextualUpdate(context.Background(), base, "sk_outra", "conv_abc123", "x")
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("erro = %v, quer 401", err)
	}
}
