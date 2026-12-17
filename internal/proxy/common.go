package proxy

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"consultar-cpf/internal/config"
	"consultar-cpf/internal/workspaces"
	"github.com/gorilla/websocket"
)

var (
	reMonitoringDisabled = regexp.MustCompile(`(?i)monitoring is not enabled`)
	reAuthError          = regexp.MustCompile(`(?i)unauthorized|forbidden|401|403|permission|api.?key|1008`)
)

func newUpgrader(cfg config.Config) websocket.Upgrader {
	return websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			if len(cfg.AllowedOrigins) == 0 {
				return true
			}
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			for _, allowed := range cfg.AllowedOrigins {
				if allowed == origin || allowed == "*" {
					return true
				}
			}
			return false
		},
	}
}

type safeWS struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (s *safeWS) writeJSON(v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn.WriteJSON(v)
}

func (s *safeWS) writeMessage(msgType int, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn.WriteMessage(msgType, data)
}

func (s *safeWS) closeWith(code int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason))
	_ = s.conn.Close()
}

func resolveAPIKey(cfg config.Config, store *workspaces.Store, workspaceID string) (string, error) {
	if workspaceID != "" && store != nil {
		ws, ok := store.GetByID(workspaceID)
		if !ok {
			return "", fmt.Errorf("Workspace %q não encontrado.", workspaceID)
		}
		if !ws.Enabled {
			return "", fmt.Errorf("Workspace %q está pausado.", ws.Name)
		}
		return ws.APIKey, nil
	}
	if store != nil {
		enabled := store.ListEnabled()
		if len(enabled) > 0 {
			return enabled[0].APIKey, nil
		}
	}
	if cfg.APIKey != "" {
		return cfg.APIKey, nil
	}
	return "", fmt.Errorf("Nenhuma chave de API ElevenLabs configurada. Adicione um workspace em Configurações.")
}

func buildUpstreamURL(wsBase, conversationID string) string {
	return fmt.Sprintf("%s/v1/convai/conversations/%s/monitor",
		strings.TrimRight(wsBase, "/"),
		url.PathEscape(conversationID),
	)
}

func formatCloseDetail(code int, reasonStr string) (isPolicyError bool, detail string) {
	isMonitoringDisabled := reMonitoringDisabled.MatchString(reasonStr)
	isAuthError := !isMonitoringDisabled && (reAuthError.MatchString(reasonStr) || (code == websocket.ClosePolicyViolation && reasonStr == ""))
	isPolicyError = code == websocket.ClosePolicyViolation || isAuthError || isMonitoringDisabled

	switch {
	case isMonitoringDisabled:
		detail = fmt.Sprintf("Monitoramento desativado no agente na ElevenLabs (%s). Ative 'Monitoring' nas configurações avançadas do agente.", reasonStr)
	case isAuthError:
		suffix := " Unauthorized"
		if reasonStr != "" {
			suffix = ": " + reasonStr
		}
		detail = fmt.Sprintf("Acesso negado pela ElevenLabs (%d%s). Verifique se a API Key tem escopo 'ElevenLabs Agents Write' e acesso EDITOR.", code, suffix)
	case reasonStr != "":
		detail = fmt.Sprintf("ElevenLabs encerrou (%d): %s", code, reasonStr)
	default:
		detail = fmt.Sprintf("upstream closed %d", code)
	}
	return isPolicyError, detail
}

func readRespBody(resp *http.Response) string {
	if resp == nil || resp.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return strings.TrimSpace(string(b))
}
