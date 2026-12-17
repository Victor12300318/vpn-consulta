package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"consultar-cpf/internal/config"
	"consultar-cpf/internal/elevenlabs"
	"consultar-cpf/internal/mock"
	"consultar-cpf/internal/proxy"
	"consultar-cpf/internal/types"
	"consultar-cpf/internal/workspaces"
)

type Server struct {
	cfg      config.Config
	store    *workspaces.Store
	el       *elevenlabs.Client
	mockMode atomic.Bool
	mux      *http.ServeMux
}

func New(cfg config.Config, store *workspaces.Store, el *elevenlabs.Client) *Server {
	s := &Server{
		cfg:   cfg,
		store: store,
		el:    el,
		mux:   http.NewServeMux(),
	}
	s.mockMode.Store(cfg.MockMode)
	s.routes()
	return s
}

func (s *Server) currentCfg() config.Config {
	c := s.cfg
	c.MockMode = s.mockMode.Load()
	return c
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("PATCH /api/config", s.handlePatchConfig)

	s.mux.HandleFunc("GET /api/workspaces", s.handleListWorkspaces)
	s.mux.HandleFunc("POST /api/workspaces", s.handleCreateWorkspace)
	s.mux.HandleFunc("POST /api/workspaces/{id}/test", s.handleTestWorkspace)
	s.mux.HandleFunc("PATCH /api/workspaces/{id}", s.handleUpdateWorkspace)
	s.mux.HandleFunc("DELETE /api/workspaces/{id}", s.handleDeleteWorkspace)

	s.mux.HandleFunc("GET /api/conversations/active", s.handleActiveConversations)
	s.mux.HandleFunc("GET /api/conversations/history", s.handleHistoryConversations)
	s.mux.HandleFunc("GET /api/conversations/{workspaceId}/{conversationId}", s.handleConversationDetail)
	s.mux.HandleFunc("GET /api/agents", s.handleListAgents)

	s.mux.HandleFunc("GET /monitor/{conversationId}", func(w http.ResponseWriter, r *http.Request) {
		proxy.HandleMonitor(w, r, s.currentCfg(), s.store, r.PathValue("conversationId"))
	})
	s.mux.HandleFunc("GET /supervisor", func(w http.ResponseWriter, r *http.Request) {
		proxy.HandleSupervisor(w, r, s.currentCfg(), s.store)
	})

	if s.cfg.StaticDir != "" {
		s.mux.HandleFunc("GET /", s.handleStatic)
	}
}

func (s *Server) Handler() http.Handler {
	return s.withCORS(s.mux)
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			allowed := len(s.cfg.AllowedOrigins) == 0
			if !allowed {
				for _, o := range s.cfg.AllowedOrigins {
					if o == origin || o == "*" {
						allowed = true
						break
					}
				}
			}
			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	total, enabled := s.store.Count()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                 "ok",
		"mock":                   s.mockMode.Load(),
		"workspacesCount":        total,
		"enabledWorkspacesCount": enabled,
	})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	total, enabled := s.store.Count()
	writeJSON(w, http.StatusOK, map[string]any{
		"pollDefaultMs":          s.cfg.PollDefaultMs,
		"mockMode":               s.mockMode.Load(),
		"workspacesCount":        total,
		"enabledWorkspacesCount": enabled,
	})
}

func (s *Server) handlePatchConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MockMode *bool `json:"mockMode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "JSON inválido.")
		return
	}
	if body.MockMode != nil {
		s.mockMode.Store(*body.MockMode)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pollDefaultMs": s.cfg.PollDefaultMs,
		"mockMode":      s.mockMode.Load(),
	})
}

func (s *Server) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	list := s.store.ListPublic()
	if s.mockMode.Load() {
		list = append(mock.MockWorkspaces(), list...)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspaces": list,
		"mockMode":   s.mockMode.Load(),
	})
}

func (s *Server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string `json:"name"`
		APIKey string `json:"apiKey"`
		Color  string `json:"color"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Corpo JSON inválido.")
		return
	}
	apiKey := strings.TrimSpace(body.APIKey)
	if apiKey == "" {
		writeError(w, http.StatusBadRequest, "A chave de API da ElevenLabs (apiKey) é obrigatória.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	check := s.el.ValidateKey(ctx, apiKey)
	ws, err := s.store.Create(workspaces.CreateInput{
		Name:         body.Name,
		APIKey:       apiKey,
		Color:        body.Color,
		AccountEmail: check.AccountEmail,
		AccountName:  check.AccountName,
		Tier:         check.Tier,
		AgentCount:   check.AgentCount,
		LastStatus:   check.Status,
		LastError:    check.Error,
	})
	if err != nil {
		if errors.Is(err, workspaces.ErrDuplicateKey) {
			writeError(w, http.StatusConflict, "Essa chave de API já está conectada em outro workspace.")
			return
		}
		if errors.Is(err, workspaces.ErrInvalidInput) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"workspace": ws,
		"check":     check,
	})
}

func (s *Server) handleTestWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if strings.HasPrefix(id, "ws_mock_") {
		writeJSON(w, http.StatusOK, map[string]any{
			"check": map[string]any{"status": "connected", "agentCount": 2, "tier": "enterprise (mock)"},
		})
		return
	}
	ws, ok := s.store.GetByID(id)
	if !ok {
		writeError(w, http.StatusNotFound, "Workspace não encontrado.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	check := s.el.ValidateKey(ctx, ws.APIKey)

	pub, err := s.store.UpdateCheckResult(id, check)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace": pub,
		"check":     check,
	})
}

func (s *Server) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in workspaces.UpdateInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "Corpo JSON inválido.")
		return
	}
	pub, err := s.store.Update(id, in)
	if err != nil {
		switch {
		case errors.Is(err, workspaces.ErrNotFound):
			writeError(w, http.StatusNotFound, "Workspace não encontrado.")
		case errors.Is(err, workspaces.ErrDuplicateKey):
			writeError(w, http.StatusConflict, "Essa chave de API já pertence a outro workspace.")
		case errors.Is(err, workspaces.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	if in.APIKey != nil {
		ws, ok := s.store.GetByID(id)
		if ok {
			ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
			defer cancel()
			check := s.el.ValidateKey(ctx, ws.APIKey)
			if updated, err := s.store.UpdateCheckResult(id, check); err == nil {
				pub = updated
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"workspace": pub})
}

func (s *Server) handleDeleteWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.Delete(id); err != nil {
		if errors.Is(err, workspaces.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Workspace não encontrado.")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) filterEnabledWorkspaces(workspaceID string) []types.Workspace {
	enabled := s.store.ListEnabled()
	if workspaceID == "" {
		return enabled
	}
	out := make([]types.Workspace, 0, 1)
	for _, w := range enabled {
		if w.ID == workspaceID {
			out = append(out, w)
		}
	}
	return out
}

func (s *Server) handleActiveConversations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	workspaceID := strings.TrimSpace(q.Get("workspaceId"))
	agentID := strings.TrimSpace(q.Get("agentId"))

	targetWss := s.filterEnabledWorkspaces(workspaceID)
	convs := make([]types.ActiveConversation, 0)
	wsErrs := make([]types.WorkspaceError, 0)

	if len(targetWss) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		realConvs, errs := s.el.AggregateActiveConversations(ctx, targetWss, agentID)
		convs = append(convs, realConvs...)
		wsErrs = append(wsErrs, errs...)
	}

	if s.mockMode.Load() {
		convs = append(convs, mock.ActiveConversations(workspaceID, agentID)...)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"conversations":   convs,
		"workspaceErrors": wsErrs,
		"pollDefaultMs":   s.cfg.PollDefaultMs,
		"mockMode":        s.mockMode.Load(),
	})
}

func (s *Server) handleHistoryConversations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	workspaceID := strings.TrimSpace(q.Get("workspaceId"))
	agentID := strings.TrimSpace(q.Get("agentId"))

	targetWss := s.filterEnabledWorkspaces(workspaceID)
	convs := make([]types.ActiveConversation, 0)
	wsErrs := make([]types.WorkspaceError, 0)

	if len(targetWss) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		realConvs, errs := s.el.AggregateHistoryConversations(ctx, targetWss, agentID)
		convs = append(convs, realConvs...)
		wsErrs = append(wsErrs, errs...)
	}

	if s.mockMode.Load() {
		convs = append(convs, mock.HistoryConversations(workspaceID)...)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"conversations":   convs,
		"workspaceErrors": wsErrs,
	})
}

func (s *Server) handleConversationDetail(w http.ResponseWriter, r *http.Request) {
	workspaceID := r.PathValue("workspaceId")
	conversationID := r.PathValue("conversationId")

	if strings.HasPrefix(workspaceID, "ws_mock_") || strings.HasPrefix(conversationID, "conv_mock_") || strings.HasPrefix(conversationID, "conv_hist_") {
		writeJSON(w, http.StatusOK, map[string]any{
			"conversation_id": conversationID,
			"workspace_id":    workspaceID,
			"status":          "mock",
			"transcript":      []any{},
		})
		return
	}

	ws, ok := s.store.GetByID(workspaceID)
	if !ok {
		writeError(w, http.StatusNotFound, "Workspace não encontrado.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	raw, err := s.el.GetConversationDetail(ctx, ws, conversationID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	targetWss := s.filterEnabledWorkspaces(workspaceID)

	agents := make([]types.AgentSummary, 0)
	wsErrs := make([]types.WorkspaceError, 0)

	if len(targetWss) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		realAgents, errs := s.el.AggregateAgents(ctx, targetWss)
		agents = append(agents, realAgents...)
		wsErrs = append(wsErrs, errs...)
	}

	if s.mockMode.Load() {
		agents = append(agents, mock.Agents(workspaceID)...)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"agents":          agents,
		"workspaceErrors": wsErrs,
	})
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	indexPath := filepath.Join(s.cfg.StaticDir, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	http.ServeFile(w, r, indexPath)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}
