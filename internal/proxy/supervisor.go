package proxy

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"consultar-cpf/internal/commands"
	"consultar-cpf/internal/config"
	"consultar-cpf/internal/mock"
	"consultar-cpf/internal/types"
	"consultar-cpf/internal/workspaces"
	"github.com/gorilla/websocket"
)

type upstreamEntry struct {
	key            string
	conversationID string
	workspaceID    string
	upstream       *safeWS
	mockCtrl       *mock.StreamController
}

func subKey(workspaceID, conversationID string) string {
	return workspaceID + "::" + conversationID
}

func HandleSupervisor(w http.ResponseWriter, r *http.Request, cfg config.Config, store *workspaces.Store) {
	upgrader := newUpgrader(cfg)
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	browser := &safeWS{conn: conn}
	defer conn.Close()

	var (
		mu        sync.Mutex
		upstreams = make(map[string]*upstreamEntry)
		closed    = false
	)

	sendToBrowser := func(msg types.SupervisorServerMessage) {
		mu.Lock()
		isClosed := closed
		mu.Unlock()
		if isClosed {
			return
		}
		_ = browser.writeJSON(msg)
	}

	closeEntry := func(k string, notify bool) {
		mu.Lock()
		entry, ok := upstreams[k]
		if ok {
			delete(upstreams, k)
		}
		mu.Unlock()
		if !ok {
			return
		}
		if entry.mockCtrl != nil {
			entry.mockCtrl.Stop()
		}
		if entry.upstream != nil {
			_ = entry.upstream.conn.Close()
		}
		if notify {
			sendToBrowser(types.SupervisorServerMessage{
				Type:           "conv_status",
				ConversationID: entry.conversationID,
				WorkspaceID:    entry.workspaceID,
				Status:         "closed",
			})
		}
	}

	defer func() {
		mu.Lock()
		closed = true
		keys := make([]string, 0, len(upstreams))
		for k := range upstreams {
			keys = append(keys, k)
		}
		mu.Unlock()
		for _, k := range keys {
			closeEntry(k, false)
		}
	}()

	openUpstream := func(target types.SubscriptionTarget) {
		convID := strings.TrimSpace(target.ConversationID)
		wsID := strings.TrimSpace(target.WorkspaceID)
		if convID == "" {
			return
		}
		k := subKey(wsID, convID)

		mu.Lock()
		if _, exists := upstreams[k]; exists {
			mu.Unlock()
			return
		}
		entry := &upstreamEntry{
			key:            k,
			conversationID: convID,
			workspaceID:    wsID,
		}
		upstreams[k] = entry
		mu.Unlock()

		sendToBrowser(types.SupervisorServerMessage{
			Type:           "conv_status",
			ConversationID: convID,
			WorkspaceID:    wsID,
			Status:         "connecting",
		})

		isMock := cfg.MockMode || strings.HasPrefix(wsID, "ws_mock_") || strings.HasPrefix(convID, "conv_mock_")
		if isMock {
			ctrl := mock.StartEventStream(convID, func(pm types.ProxyMessage) {
				if pm.Type == "proxy_status" {
					sendToBrowser(types.SupervisorServerMessage{
						Type:           "conv_status",
						ConversationID: convID,
						WorkspaceID:    wsID,
						Status:         pm.Status,
						Detail:         pm.Detail,
					})
				} else if pm.Type == "event" {
					sendToBrowser(types.SupervisorServerMessage{
						Type:           "conv_event",
						ConversationID: convID,
						WorkspaceID:    wsID,
						Event:          pm.Event,
					})
				}
			})
			mu.Lock()
			if _, stillHere := upstreams[k]; stillHere {
				entry.mockCtrl = ctrl
			} else {
				ctrl.Stop()
			}
			mu.Unlock()
			return
		}

		apiKey, err := resolveAPIKey(cfg, store, wsID)
		if err != nil {
			sendToBrowser(types.SupervisorServerMessage{
				Type:           "conv_status",
				ConversationID: convID,
				WorkspaceID:    wsID,
				Status:         "error",
				Detail:         err.Error(),
			})
			closeEntry(k, false)
			return
		}

		go func() {
			upstreamURL := buildUpstreamURL(cfg.WSBase, convID)
			hdr := http.Header{}
			hdr.Set("xi-api-key", apiKey)

			uConn, resp, err := websocket.DefaultDialer.Dial(upstreamURL, hdr)
			if err != nil {
				detail := err.Error()
				if resp != nil {
					body := readRespBody(resp)
					detail = fmt.Sprintf("HTTP %d %s: %s", resp.StatusCode, resp.Status, body)
				}
				if reAuthError.MatchString(detail) {
					detail = "Acesso negado pela ElevenLabs: " + detail
				}
				sendToBrowser(types.SupervisorServerMessage{
					Type:           "conv_status",
					ConversationID: convID,
					WorkspaceID:    wsID,
					Status:         "error",
					Detail:         detail,
				})
				closeEntry(k, false)
				return
			}

			mu.Lock()
			_, stillSubscribed := upstreams[k]
			if !stillSubscribed {
				mu.Unlock()
				_ = uConn.Close()
				return
			}
			entry.upstream = &safeWS{conn: uConn}
			mu.Unlock()

			sendToBrowser(types.SupervisorServerMessage{
				Type:           "conv_status",
				ConversationID: convID,
				WorkspaceID:    wsID,
				Status:         "open",
			})

			for {
				_, data, err := uConn.ReadMessage()
				if err != nil {
					if ce, ok := err.(*websocket.CloseError); ok {
						isPolicy, detail := formatCloseDetail(ce.Code, ce.Text)
						st := "closed"
						if isPolicy {
							st = "error"
						}
						sendToBrowser(types.SupervisorServerMessage{
							Type:           "conv_status",
							ConversationID: convID,
							WorkspaceID:    wsID,
							Status:         st,
							Detail:         detail,
						})
					} else {
						mu.Lock()
						_, exists := upstreams[k]
						mu.Unlock()
						if exists {
							sendToBrowser(types.SupervisorServerMessage{
								Type:           "conv_status",
								ConversationID: convID,
								WorkspaceID:    wsID,
								Status:         "error",
								Detail:         err.Error(),
							})
						}
					}
					closeEntry(k, false)
					return
				}

				var raw json.RawMessage
				if json.Valid(data) {
					raw = json.RawMessage(data)
				} else {
					raw, _ = json.Marshal(string(data))
				}
				sendToBrowser(types.SupervisorServerMessage{
					Type:           "conv_event",
					ConversationID: convID,
					WorkspaceID:    wsID,
					Event:          raw,
				})
			}
		}()
	}

	findEntry := func(wsID, convID string) *upstreamEntry {
		mu.Lock()
		defer mu.Unlock()
		if e, ok := upstreams[subKey(wsID, convID)]; ok {
			return e
		}
		// Fallback by conversationId if workspaceId omitted
		for _, e := range upstreams {
			if e.conversationID == convID {
				return e
			}
		}
		return nil
	}

	sendToBrowser(types.SupervisorServerMessage{Type: "supervisor_status", Status: "open"})

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var msg types.SupervisorClientMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			sendToBrowser(types.SupervisorServerMessage{
				Type:   "supervisor_status",
				Status: "error",
				Detail: "Invalid JSON message.",
			})
			continue
		}

		switch msg.Type {
		case "subscribe":
			targets := msg.Subscriptions
			for _, id := range msg.ConversationIDs {
				targets = append(targets, types.SubscriptionTarget{ConversationID: id, WorkspaceID: msg.WorkspaceID})
			}
			for _, tgt := range targets {
				openUpstream(tgt)
			}

		case "unsubscribe":
			targets := msg.Subscriptions
			for _, id := range msg.ConversationIDs {
				targets = append(targets, types.SubscriptionTarget{ConversationID: id, WorkspaceID: msg.WorkspaceID})
			}
			for _, tgt := range targets {
				if entry := findEntry(tgt.WorkspaceID, tgt.ConversationID); entry != nil {
					closeEntry(entry.key, true)
				}
			}

		case "command":
			cmd, err := commands.Validate(msg.Command)
			if err != nil {
				sendToBrowser(types.SupervisorServerMessage{
					Type:           "command_error",
					ConversationID: msg.ConversationID,
					WorkspaceID:    msg.WorkspaceID,
					Detail:         err.Error(),
				})
				continue
			}
			entry := findEntry(msg.WorkspaceID, msg.ConversationID)
			if entry == nil {
				sendToBrowser(types.SupervisorServerMessage{
					Type:           "command_error",
					ConversationID: msg.ConversationID,
					WorkspaceID:    msg.WorkspaceID,
					Detail:         "Conversation not subscribed.",
				})
				continue
			}
			if entry.mockCtrl != nil {
				entry.mockCtrl.HandleCommand(cmd)
				sendToBrowser(types.SupervisorServerMessage{
					Type:           "command_ack",
					ConversationID: msg.ConversationID,
					WorkspaceID:    entry.workspaceID,
					CommandType:    string(cmd.CommandType),
				})
				continue
			}
			if entry.upstream == nil {
				sendToBrowser(types.SupervisorServerMessage{
					Type:           "command_error",
					ConversationID: msg.ConversationID,
					WorkspaceID:    entry.workspaceID,
					Detail:         "Upstream not connected.",
				})
				continue
			}
			b, _ := json.Marshal(cmd)
			if err := entry.upstream.writeMessage(websocket.TextMessage, b); err != nil {
				sendToBrowser(types.SupervisorServerMessage{
					Type:           "command_error",
					ConversationID: msg.ConversationID,
					WorkspaceID:    entry.workspaceID,
					Detail:         "Upstream not connected.",
				})
				continue
			}
			sendToBrowser(types.SupervisorServerMessage{
				Type:           "command_ack",
				ConversationID: msg.ConversationID,
				WorkspaceID:    entry.workspaceID,
				CommandType:    string(cmd.CommandType),
			})

		default:
			sendToBrowser(types.SupervisorServerMessage{
				Type:   "supervisor_status",
				Status: "error",
				Detail: fmt.Sprintf("Unknown message type: %s", msg.Type),
			})
		}
	}
}
