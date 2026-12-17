package proxy

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"consultar-cpf/internal/commands"
	"consultar-cpf/internal/config"
	"consultar-cpf/internal/mock"
	"consultar-cpf/internal/types"
	"consultar-cpf/internal/workspaces"
	"github.com/gorilla/websocket"
)

func HandleMonitor(w http.ResponseWriter, r *http.Request, cfg config.Config, store *workspaces.Store, conversationID string) {
	if strings.TrimSpace(conversationID) == "" {
		http.Error(w, "conversationId required", http.StatusBadRequest)
		return
	}

	upgrader := newUpgrader(cfg)
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	browser := &safeWS{conn: conn}
	defer conn.Close()

	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	isMock := cfg.MockMode || strings.HasPrefix(workspaceID, "ws_mock_") || strings.HasPrefix(conversationID, "conv_mock_")

	sendToBrowser := func(msg types.ProxyMessage) {
		_ = browser.writeJSON(msg)
	}

	if isMock {
		ctrl := mock.StartEventStream(conversationID, sendToBrowser)
		defer ctrl.Stop()

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			cmd, err := commands.Validate(data)
			if err != nil {
				sendToBrowser(types.ProxyMessage{Type: "command_error", Detail: err.Error()})
				continue
			}
			ctrl.HandleCommand(cmd)
			sendToBrowser(types.ProxyMessage{Type: "command_ack", CommandType: string(cmd.CommandType)})
		}
	}

	apiKey, err := resolveAPIKey(cfg, store, workspaceID)
	if err != nil {
		sendToBrowser(types.ProxyMessage{Type: "proxy_status", Status: "error", Detail: err.Error()})
		browser.closeWith(4008, "missing_api_key")
		return
	}

	sendToBrowser(types.ProxyMessage{Type: "proxy_status", Status: "connecting"})

	upstreamURL := buildUpstreamURL(cfg.WSBase, conversationID)
	hdr := http.Header{}
	hdr.Set("xi-api-key", apiKey)

	upstreamConn, resp, err := websocket.DefaultDialer.Dial(upstreamURL, hdr)
	if err != nil {
		detail := err.Error()
		if resp != nil {
			body := readRespBody(resp)
			detail = fmt.Sprintf("HTTP %d %s: %s", resp.StatusCode, resp.Status, body)
		}
		if reAuthError.MatchString(detail) {
			detail = "Acesso negado pela ElevenLabs: " + detail
		}
		sendToBrowser(types.ProxyMessage{Type: "proxy_status", Status: "error", Detail: detail})
		return
	}
	upstream := &safeWS{conn: upstreamConn}
	defer upstreamConn.Close()

	sendToBrowser(types.ProxyMessage{Type: "proxy_status", Status: "open"})

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, data, err := upstreamConn.ReadMessage()
			if err != nil {
				if ce, ok := err.(*websocket.CloseError); ok {
					isPolicy, detail := formatCloseDetail(ce.Code, ce.Text)
					st := "closed"
					if isPolicy {
						st = "error"
					}
					sendToBrowser(types.ProxyMessage{Type: "proxy_status", Status: st, Detail: detail})
					if isPolicy {
						browser.closeWith(4008, "policy_error")
					} else {
						browser.closeWith(websocket.CloseNormalClosure, "upstream closed")
					}
				} else {
					sendToBrowser(types.ProxyMessage{Type: "proxy_status", Status: "error", Detail: err.Error()})
				}
				return
			}
			var raw json.RawMessage
			if json.Valid(data) {
				raw = json.RawMessage(data)
			} else {
				raw, _ = json.Marshal(string(data))
			}
			sendToBrowser(types.ProxyMessage{Type: "event", Event: raw})
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		cmd, err := commands.Validate(data)
		if err != nil {
			sendToBrowser(types.ProxyMessage{Type: "command_error", Detail: err.Error()})
			continue
		}
		b, _ := json.Marshal(cmd)
		if err := upstream.writeMessage(websocket.TextMessage, b); err != nil {
			sendToBrowser(types.ProxyMessage{Type: "command_error", Detail: "Upstream not connected."})
			continue
		}
		sendToBrowser(types.ProxyMessage{Type: "command_ack", CommandType: string(cmd.CommandType)})
	}
}
