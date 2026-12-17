package elevenlabs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"consultar-cpf/internal/types"
)

func TestValidateKeyAndMultiWorkspaceAggregation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("xi-api-key")
		switch r.URL.Path {
		case "/v1/user":
			if key == "bad_key" || key == "scoped_agents_only" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"detail":"missing_permissions"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"first_name": "Victor",
				"subscription": map[string]any{
					"tier": "enterprise",
				},
			})
		case "/v1/convai/agents":
			if key == "key_ws1" || key == "scoped_agents_only" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"agents": []map[string]any{
						{"agent_id": "ag_1", "name": "Agente Bia"},
						{"agent_id": "ag_2", "name": "Agente Clara"},
					},
				})
				return
			}
			if key == "key_ws2" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"agents": []map[string]any{
						{"agent_id": "ag_3", "name": "Agente Rafael"},
					},
				})
				return
			}
			w.WriteHeader(http.StatusForbidden)
		case "/v1/convai/conversations":
			exclude := r.URL.Query()["exclude_statuses"]
			// Active call request passes exclude_statuses
			if len(exclude) > 0 {
				if key == "key_ws1" || key == "scoped_agents_only" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"conversations": []map[string]any{
							{
								"conversation_id":      "conv_1",
								"agent_id":             "ag_1",
								"agent_name":           "Agente Bia",
								"start_time_unix_secs": 1700000100,
								"status":               "in-progress",
								"message_count":        4,
								"direction":            "inbound",
							},
							{
								"conversation_id":      "conv_done_filtered",
								"agent_id":             "ag_1",
								"start_time_unix_secs": 1700000050,
								"status":               "done",
							},
						},
					})
					return
				}
				if key == "key_ws2" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"conversations": []map[string]any{
							{
								"conversation_id":      "conv_2",
								"agent_id":             "ag_3",
								"agent_name":           "Agente Rafael",
								"start_time_unix_secs": time.Now().Unix() - 30,
								"status":               "in-progress",
								"message_count":        2,
							},
						},
					})
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`expired`))
				return
			}
			// History call
			_ = json.NewEncoder(w).Encode(map[string]any{
				"conversations": []map[string]any{
					{
						"conversation_id":      "conv_hist_1",
						"agent_id":             "ag_1",
						"agent_name":           "Agente Bia",
						"start_time_unix_secs": 1699999000,
						"call_duration_secs":   195,
						"status":               "done",
						"call_successful":      "success",
					},
				},
			})
		case "/v1/convai/conversations/conv_2":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"environment": "production",
				"metadata": map[string]any{
					"phone_call": map[string]any{
						"external_number": "21976551500",
						"agent_number":    "8100",
						"call_sid":        "SCL_test123",
					},
				},
				"transcript": []map[string]any{
					{"role": "agent", "message": "Olá, como posso ajudar?"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL)

	// 1. Validate good key
	res := client.ValidateKey(context.Background(), "key_ws1")
	if res.Status != "connected" || res.AgentCount != 2 || res.Tier != "enterprise" {
		t.Fatalf("unexpected ValidateKey result: %+v", res)
	}

	// 1b. Validate scoped key (ElevenAgents only, /v1/user returns 401 missing_permissions)
	scopedRes := client.ValidateKey(context.Background(), "scoped_agents_only")
	if scopedRes.Status != "connected" || scopedRes.AgentCount != 2 {
		t.Fatalf("expected scoped ElevenAgents-only key to connect, got: %+v", scopedRes)
	}

	// 2. Validate bad key
	badRes := client.ValidateKey(context.Background(), "bad_key")
	if badRes.Status != "auth_error" {
		t.Fatalf("expected auth_error, got %+v", badRes)
	}

	// 3. Aggregate across 3 workspaces (2 good + 1 failing)
	wss := []types.Workspace{
		{ID: "ws1", Name: "Matriz", APIKey: "key_ws1", Color: "#142B4A", Enabled: true},
		{ID: "ws2", Name: "Filial", APIKey: "key_ws2", Color: "#F58220", Enabled: true},
		{ID: "ws3", Name: "Expirado", APIKey: "bad_key", Color: "#DC2626", Enabled: true},
	}

	convs, wsErrs := client.AggregateActiveConversations(context.Background(), wss, "")
	if len(convs) != 2 {
		t.Fatalf("expected 2 in-progress conversations, got %d (%+v)", len(convs), convs)
	}
	if convs[0].ConversationID != "conv_2" || convs[0].WorkspaceID != "ws2" {
		t.Fatalf("expected conv_2 first (newest), got %+v", convs[0])
	}
	if convs[0].CallerNumber != "21976551500" || convs[0].CallSID != "SCL_test123" || convs[0].LastTurnText != "Olá, como posso ajudar?" {
		t.Fatalf("expected enriched SIP/transcript fields on recent conv_2, got %+v", convs[0])
	}
	if len(wsErrs) != 1 || wsErrs[0].WorkspaceID != "ws3" {
		t.Fatalf("expected 1 isolated error for ws3, got %+v", wsErrs)
	}

	agents, agErrs := client.AggregateAgents(context.Background(), wss)
	if len(agents) != 3 || len(agErrs) != 1 {
		t.Fatalf("expected 3 agents and 1 error, got %d agents, %d errors", len(agents), len(agErrs))
	}
}
