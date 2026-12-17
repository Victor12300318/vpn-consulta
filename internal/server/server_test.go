package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"consultar-cpf/internal/config"
	"consultar-cpf/internal/elevenlabs"
	"consultar-cpf/internal/workspaces"
)

func TestServerWorkspacesAndConversationsEndpoints(t *testing.T) {
	fakeEleven := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("xi-api-key")
		switch r.URL.Path {
		case "/v1/user":
			if key == "bad" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"first_name":   "Victor",
				"email":        "victor@inexx.com",
				"subscription": map[string]any{"tier": "enterprise"},
			})
		case "/v1/convai/agents":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"agents": []map[string]any{
					{"agent_id": "ag_1", "name": "Bia"},
				},
			})
		case "/v1/convai/conversations":
			if len(r.URL.Query()["exclude_statuses"]) > 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"conversations": []map[string]any{
						{
							"conversation_id":      "conv_live_1",
							"agent_id":             "ag_1",
							"agent_name":           "Bia",
							"start_time_unix_secs": 1700000100,
							"status":               "in-progress",
							"message_count":        3,
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"conversations": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeEleven.Close()

	store, err := workspaces.NewStore(filepath.Join(t.TempDir(), "ws.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		BaseURL:       fakeEleven.URL,
		WSBase:        config.DeriveWSBase(fakeEleven.URL),
		PollDefaultMs: 4000,
		MockMode:      false,
	}
	srv := New(cfg, store, elevenlabs.NewClient(cfg.BaseURL))

	// 1. Health check
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health expected 200, got %d", rec.Code)
	}

	// 2. Create workspace via POST /api/workspaces
	body := bytes.NewBufferString(`{"name":"Workspace Principal","apiKey":"sk_live_abc123456789","color":"#142B4A"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces", body)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create workspace expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk_live_abc123456789") {
		t.Fatal("API response leaked plaintext apiKey!")
	}

	var createResp struct {
		Workspace struct {
			ID         string `json:"id"`
			LastStatus string `json:"lastStatus"`
			MaskedKey  string `json:"maskedKey"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &createResp)
	if createResp.Workspace.LastStatus != "connected" {
		t.Fatalf("expected connected workspace, got %+v", createResp.Workspace)
	}

	// 3. Active conversations should aggregate from created workspace
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations/active", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("active expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "conv_live_1") || !strings.Contains(rec.Body.String(), "Workspace Principal") {
		t.Fatalf("unexpected active conversations body: %s", rec.Body.String())
	}

	// 4. Delete workspace
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+createResp.Workspace.ID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete expected 200, got %d", rec.Code)
	}
}
