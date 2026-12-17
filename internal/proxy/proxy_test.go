package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"consultar-cpf/internal/config"
	"consultar-cpf/internal/types"
	"consultar-cpf/internal/workspaces"
	"github.com/gorilla/websocket"
)

func TestSupervisorMultiplexedProxyAndAPIKeyHeader(t *testing.T) {
	receivedKey := make(chan string, 2)
	receivedCmd := make(chan string, 2)

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	fakeEleven := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedKey <- r.Header.Get("xi-api-key")
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade error: %v", err)
			return
		}
		defer conn.Close()

		// Send initial event from upstream ElevenLabs
		_ = conn.WriteJSON(map[string]any{
			"type": "agent_response",
			"agent_response_event": map[string]any{
				"agent_response": "Olá da ElevenLabs real",
				"event_id":       1,
			},
		})

		// Read control command forwarded by proxy
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			receivedCmd <- string(msg)
		}
	}))
	defer fakeEleven.Close()

	store, err := workspaces.NewStore(filepath.Join(t.TempDir(), "ws.json"))
	if err != nil {
		t.Fatal(err)
	}
	wsPub, err := store.Create(workspaces.CreateInput{
		Name:   "WS Alpha",
		APIKey: "sk_alpha_secret_1234",
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		WSBase:   config.DeriveWSBase(fakeEleven.URL),
		MockMode: false,
	}

	supServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		HandleSupervisor(w, r, cfg, store)
	}))
	defer supServer.Close()

	clientWS, _, err := websocket.DefaultDialer.Dial(config.DeriveWSBase(supServer.URL), nil)
	if err != nil {
		t.Fatalf("dial supervisor: %v", err)
	}
	defer clientWS.Close()

	// Expect supervisor_status open
	var first types.SupervisorServerMessage
	if err := clientWS.ReadJSON(&first); err != nil {
		t.Fatalf("read first: %v", err)
	}
	if first.Type != "supervisor_status" || first.Status != "open" {
		t.Fatalf("unexpected first message: %+v", first)
	}

	// Subscribe to conv_123 belonging to wsPub.ID
	err = clientWS.WriteJSON(map[string]any{
		"type": "subscribe",
		"subscriptions": []map[string]string{
			{"conversationId": "conv_123", "workspaceId": wsPub.ID},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case k := <-receivedKey:
		if k != "sk_alpha_secret_1234" {
			t.Fatalf("expected xi-api-key sk_alpha_secret_1234, got %q", k)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for upstream xi-api-key")
	}

	// Read conv_status connecting + open + conv_event
	gotEvent := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !gotEvent {
		var msg types.SupervisorServerMessage
		if err := clientWS.ReadJSON(&msg); err != nil {
			t.Fatalf("read loop: %v", err)
		}
		if msg.Type == "conv_event" && msg.ConversationID == "conv_123" && msg.WorkspaceID == wsPub.ID {
			if !strings.Contains(string(msg.Event), "Olá da ElevenLabs real") {
				t.Fatalf("unexpected event payload: %s", string(msg.Event))
			}
			gotEvent = true
		}
	}
	if !gotEvent {
		t.Fatal("did not receive forwarded conv_event")
	}

	// Send contextual_update command
	err = clientWS.WriteJSON(map[string]any{
		"type":           "command",
		"conversationId": "conv_123",
		"workspaceId":    wsPub.ID,
		"command": map[string]any{
			"command_type": "contextual_update",
			"parameters": map[string]any{
				"contextual_update": "Cliente VIP, priorizar.",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case raw := <-receivedCmd:
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		if m["command_type"] != "contextual_update" {
			t.Fatalf("expected contextual_update forwarded, got %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for forwarded command")
	}
}
