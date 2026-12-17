package mock

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"consultar-cpf/internal/types"
)

var startedAt = time.Now().Unix()

func strPtr(s string) *string { return &s }

func MockWorkspaces() []types.PublicWorkspace {
	now := time.Now().Unix()
	return []types.PublicWorkspace{
		{
			ID:            "ws_mock_geap",
			Name:          "GEAP Saúde (Demo)",
			MaskedKey:     "sk_mo••••demo1",
			Color:         "#142B4A",
			Enabled:       true,
			AccountEmail:  "operacao@inexx.demo",
			Tier:          "enterprise (mock)",
			AgentCount:    2,
			LastStatus:    "connected",
			LastCheckedAt: now,
			CreatedAt:     startedAt,
		},
		{
			ID:            "ws_mock_inexx",
			Name:          "Inexx Telecom (Demo)",
			MaskedKey:     "sk_mo••••demo2",
			Color:         "#F58220",
			Enabled:       true,
			AccountEmail:  "suporte@inexx.demo",
			Tier:          "enterprise (mock)",
			AgentCount:    2,
			LastStatus:    "connected",
			LastCheckedAt: now,
			CreatedAt:     startedAt,
		},
	}
}

func ActiveConversations(workspaceID, agentID string) []types.ActiveConversation {
	elapsed := time.Now().Unix() - startedAt
	if elapsed < 0 {
		elapsed = 0
	}
	all := []types.ActiveConversation{
		{
			ConversationID:    "conv_mock_001",
			WorkspaceID:       "ws_mock_geap",
			WorkspaceName:     "GEAP Saúde (Demo)",
			WorkspaceColor:    "#142B4A",
			AgentID:           "agent_mock_support",
			AgentName:         strPtr("Agente Bia · SAC"),
			StartTimeUnixSecs: startedAt - 120,
			CallDurationSecs:  120 + elapsed,
			MessageCount:      5 + int(elapsed/5),
			Status:            "in-progress",
			Direction:         strPtr("inbound"),
			Source:            strPtr("twilio"),
		},
		{
			ConversationID:    "conv_mock_002",
			WorkspaceID:       "ws_mock_inexx",
			WorkspaceName:     "Inexx Telecom (Demo)",
			WorkspaceColor:    "#F58220",
			AgentID:           "agent_mock_sales",
			AgentName:         strPtr("Agente Rafael · Retenção"),
			StartTimeUnixSecs: startedAt - 45,
			CallDurationSecs:  45 + elapsed,
			MessageCount:      3 + int(elapsed/4),
			Status:            "in-progress",
			Direction:         strPtr("outbound"),
			Source:            strPtr("sip_trunk"),
		},
		{
			ConversationID:    "conv_mock_003",
			WorkspaceID:       "ws_mock_inexx",
			WorkspaceName:     "Inexx Telecom (Demo)",
			WorkspaceColor:    "#F58220",
			AgentID:           "agent_mock_tech",
			AgentName:         strPtr("Agente Clara · Suporte N1"),
			StartTimeUnixSecs: startedAt - 210,
			CallDurationSecs:  210 + elapsed,
			MessageCount:      7 + int(elapsed/6),
			Status:            "in-progress",
			Direction:         strPtr("inbound"),
			Source:            strPtr("sip_trunk"),
		},
	}
	out := make([]types.ActiveConversation, 0, len(all))
	for _, c := range all {
		if workspaceID != "" && c.WorkspaceID != workspaceID {
			continue
		}
		if agentID != "" && c.AgentID != agentID {
			continue
		}
		out = append(out, c)
	}
	return out
}

func HistoryConversations(workspaceID string) []types.ActiveConversation {
	all := []types.ActiveConversation{
		{
			ConversationID:    "conv_hist_88409",
			WorkspaceID:       "ws_mock_inexx",
			WorkspaceName:     "Inexx Telecom (Demo)",
			WorkspaceColor:    "#F58220",
			AgentID:           "agent_mock_tech",
			AgentName:         strPtr("Agente Clara · Suporte N1"),
			StartTimeUnixSecs: startedAt - 1800,
			CallDurationSecs:  198,
			MessageCount:      12,
			Status:            "done",
			CallSuccessful:    "success",
			Direction:         strPtr("inbound"),
			Source:            strPtr("sip_trunk"),
		},
		{
			ConversationID:    "conv_hist_88405",
			WorkspaceID:       "ws_mock_geap",
			WorkspaceName:     "GEAP Saúde (Demo)",
			WorkspaceColor:    "#142B4A",
			AgentID:           "agent_mock_support",
			AgentName:         strPtr("Agente Bia · SAC"),
			StartTimeUnixSecs: startedAt - 3600,
			CallDurationSecs:  174,
			MessageCount:      10,
			Status:            "done",
			CallSuccessful:    "success",
			Direction:         strPtr("inbound"),
			Source:            strPtr("twilio"),
		},
	}
	out := make([]types.ActiveConversation, 0, len(all))
	for _, c := range all {
		if workspaceID != "" && c.WorkspaceID != workspaceID {
			continue
		}
		out = append(out, c)
	}
	return out
}

func Agents(workspaceID string) []types.AgentSummary {
	t1 := startedAt - 120
	t2 := startedAt - 45
	all := []types.AgentSummary{
		{AgentID: "agent_mock_support", Name: "Agente Bia · SAC", WorkspaceID: "ws_mock_geap", WorkspaceName: "GEAP Saúde (Demo)", WorkspaceColor: "#142B4A", LastCallTimeUnixSecs: &t1},
		{AgentID: "agent_mock_billing", Name: "Agente Financeiro", WorkspaceID: "ws_mock_geap", WorkspaceName: "GEAP Saúde (Demo)", WorkspaceColor: "#142B4A", LastCallTimeUnixSecs: &t1},
		{AgentID: "agent_mock_sales", Name: "Agente Rafael · Retenção", WorkspaceID: "ws_mock_inexx", WorkspaceName: "Inexx Telecom (Demo)", WorkspaceColor: "#F58220", LastCallTimeUnixSecs: &t2},
		{AgentID: "agent_mock_tech", Name: "Agente Clara · Suporte N1", WorkspaceID: "ws_mock_inexx", WorkspaceName: "Inexx Telecom (Demo)", WorkspaceColor: "#F58220", LastCallTimeUnixSecs: &t2},
	}
	out := make([]types.AgentSummary, 0, len(all))
	for _, a := range all {
		if workspaceID != "" && a.WorkspaceID != workspaceID {
			continue
		}
		out = append(out, a)
	}
	return out
}

type scriptTurn struct {
	role         string
	text         string
	toolName     string
	url          string
	method       string
	requestBody  map[string]any
	llmParams    map[string]any
	responseBody map[string]any
	execMs       int
	llmLatencyMs int
}

var script = []scriptTurn{
	{role: "agent", text: "Olá! Obrigado por entrar em contato. Como posso ajudar você hoje?"},
	{role: "user", text: "Olá, gostaria de consultar as informações do meu plano de saúde, meu nome é Núbia."},
	{role: "agent", text: "Com certeza, Núbia. Pode me confirmar seu CPF e telefone para consulta?"},
	{role: "user", text: "Meu CPF é 82829870778 e telefone 21995596756."},
	{
		role:     "tool",
		toolName: "consultar_beneficiario",
		url:      "https://n8n.hdstec.com.br/webhook/c025d644-6ca7-436d-a442-geap-consultar-cliente",
		method:   "POST",
		requestBody: map[string]any{
			"cpf":               "82829870778",
			"telefone":          "21995596756",
			"IdConversa":        "conv_0101m030vxt3efzba35wwqff3gdr",
			"nome_requisitante": "Núbia",
		},
		llmParams: map[string]any{
			"cpf":      "82829870778",
			"telefone": "21995596756",
		},
		responseBody: map[string]any{
			"clienteEncontrado": true,
			"numCarteira":       5901013029140092,
			"nomPessoa":         "NUBIA DE CARVALHO MOTTA",
			"statusPlano":       "Ativo",
			"nmeCidade":         "RIO DE JANEIRO",
		},
		execMs:       380,
		llmLatencyMs: 245,
	},
	{role: "agent", text: "Encontrei seu cadastro, Sra. Núbia. Seu plano está Ativo com carteirinha 5901013029140092. Posso transferir ou auxiliar em algo mais?"},
	{role: "user", text: "Quero confirmar se preciso de atendimento humano ou se já está tudo resolvido."},
}

type StreamController struct {
	stopCh chan struct{}
	seq    atomic.Int64
	sendFn func(types.ProxyMessage)
	convID string
}

func StartEventStream(conversationID string, send func(types.ProxyMessage)) *StreamController {
	sc := &StreamController{
		stopCh: make(chan struct{}),
		sendFn: send,
		convID: conversationID,
	}

	send(types.ProxyMessage{
		Type:   "proxy_status",
		Status: "open",
		Detail: fmt.Sprintf("MOCK stream para %s", conversationID),
	})

	// Initial backlog (~3 events like ElevenLabs cached backlog)
	for k := 0; k < 3 && k < len(script); k++ {
		id := sc.seq.Add(1)
		send(types.ProxyMessage{
			Type:  "event",
			Event: buildEvent(conversationID, script[k], id, true),
		})
	}

	go func() {
		idx := 3
		ticker := time.NewTicker(3500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-sc.stopCh:
				return
			case <-ticker.C:
				if idx >= len(script) {
					idx = 0
				}
				id := sc.seq.Add(1)
				send(types.ProxyMessage{
					Type:  "event",
					Event: buildEvent(conversationID, script[idx], id, false),
				})
				idx++
			}
		}
	}()

	return sc
}

func (sc *StreamController) Stop() {
	select {
	case <-sc.stopCh:
	default:
		close(sc.stopCh)
	}
}

// HandleCommand emits realistic mock feedback events for all 6 control commands.
func (sc *StreamController) HandleCommand(cmd types.ControlCommand) {
	id := sc.seq.Add(1)
	ts := time.Now().Unix()
	var text string
	switch cmd.CommandType {
	case types.CmdContextualUpdate:
		ctxText, _ := cmd.Parameters["contextual_update"].(string)
		text = fmt.Sprintf("[Contexto injetado no agente] %s", ctxText)
	case types.CmdEnableHumanTakeover:
		text = "[Takeover humano ativado] IA pausada; operador assumiu a conversa."
	case types.CmdDisableHumanTakeover:
		text = "[Takeover humano encerrado] Controle devolvido ao agente de IA."
	case types.CmdSendHumanMessage:
		msgText, _ := cmd.Parameters["text"].(string)
		ev, _ := json.Marshal(map[string]any{
			"type":            "human_operator_message",
			"conversation_id": sc.convID,
			"event_id":        id,
			"timestamp_unix":  ts,
			"role":            "human",
			"text":            msgText,
		})
		sc.sendFn(types.ProxyMessage{Type: "event", Event: ev})
		return
	case types.CmdTransferToNumber:
		phone, _ := cmd.Parameters["phone_number"].(string)
		text = fmt.Sprintf("[Transferência solicitada] Encaminhando chamada para %s...", phone)
	case types.CmdEndCall:
		text = "[Chamada encerrada pelo supervisor via comando end_call]"
	}

	ev, _ := json.Marshal(map[string]any{
		"type":            "monitoring_system_event",
		"conversation_id": sc.convID,
		"event_id":        id,
		"timestamp_unix":  ts,
		"role":            "system",
		"text":            text,
	})
	sc.sendFn(types.ProxyMessage{Type: "event", Event: ev})
}

func buildEvent(conversationID string, turn scriptTurn, eventID int64, backlog bool) json.RawMessage {
	ts := time.Now().Unix()
	if turn.role == "tool" {
		payload := map[string]any{
			"type": "agent_tool_response",
			"agent_tool_response": map[string]any{
				"tool_name":         turn.toolName,
				"tool_call_id":      fmt.Sprintf("fc_%s_%d", conversationID, eventID),
				"tool_type":         "webhook",
				"url":               turn.url,
				"method":            turn.method,
				"request_body":      turn.requestBody,
				"llm_parameters":    turn.llmParams,
				"response_body":     turn.responseBody,
				"execution_time_ms": turn.execMs,
				"llm_latency_ms":    turn.llmLatencyMs,
				"is_error":          false,
				"is_called":         true,
				"status":            "success",
				"event_id":          eventID,
			},
			"conversation_id": conversationID,
			"event_id":        eventID,
			"timestamp_unix":  ts,
			"backlog":         backlog,
		}
		b, _ := json.Marshal(payload)
		return b
	}

	payload := map[string]any{
		"conversation_id": conversationID,
		"event_id":        eventID,
		"timestamp_unix":  ts,
		"role":            turn.role,
		"text":            turn.text,
		"backlog":         backlog,
	}
	if turn.role == "agent" {
		payload["type"] = "agent_response"
		payload["agent_response_event"] = map[string]any{
			"agent_response": turn.text,
			"event_id":       eventID,
		}
	} else {
		payload["type"] = "user_transcript"
		payload["user_transcription_event"] = map[string]any{
			"user_transcript": turn.text,
			"event_id":        eventID,
		}
	}
	b, _ := json.Marshal(payload)
	return b
}
