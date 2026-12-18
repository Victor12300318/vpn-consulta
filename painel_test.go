package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"consultar-cpf/internal/config"
	"consultar-cpf/internal/elevenlabs"
	"consultar-cpf/internal/proxy"
	"consultar-cpf/internal/workspaces"
	"github.com/gorilla/websocket"
)

func TestPainelExigeLogin(t *testing.T) {
	t.Setenv("WORKSPACES_FILE", filepath.Join(t.TempDir(), "workspaces.json"))
	t.Setenv("MOCK_MODE", "true")
	apiKey, painelUsuario, painelSenha = "chave-api", "victor", "segredo"
	defer func() { apiKey, painelUsuario, painelSenha = "", "", "" }()
	mux := montaRotas()

	pede := func(metodo, alvo, corpo string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(metodo, alvo, strings.NewReader(corpo))
		if corpo != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}

	// Sem login: página redireciona, API e monitor respondem 401.
	if rec := pede("GET", "/", "", nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("GET / sem login = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	for _, alvo := range []string{"/api/workspaces", "/api/acompanhamentos", "/api/desempenho", "/api/conversations/active", "/painel/cpf.js"} {
		if rec := pede("GET", alvo, "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s sem login = %d, quer 401", alvo, rec.Code)
		}
	}
	if rec := pede("GET", "/health", "", nil); rec.Code != 200 {
		t.Errorf("/health = %d, quer 200 sem login", rec.Code)
	}

	// Usuário ou senha errados não entram; a API_KEY não serve de senha.
	for _, f := range []url.Values{
		{"usuario": {"victor"}, "senha": {"errada"}},
		{"usuario": {"outro"}, "senha": {"segredo"}},
		{"usuario": {"victor"}, "senha": {"chave-api"}},
	} {
		if rec := pede("POST", "/login", f.Encode(), nil); rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
			t.Errorf("login %v = %d", f, rec.Code)
		}
	}

	// O header X-API-Key continua valendo para chamadas de sistema.
	r := httptest.NewRequest("GET", "/api/acompanhamentos", nil)
	r.Header.Set("X-API-Key", "chave-api")
	if rec := httptest.NewRecorder(); func() int { mux.ServeHTTP(rec, r); return rec.Code }() != 200 {
		t.Errorf("X-API-Key no painel não liberou")
	}

	// Usuário e senha certos geram o cookie, que libera tudo.
	rec := pede("POST", "/login", url.Values{"usuario": {"victor"}, "senha": {"segredo"}}.Encode(), nil)
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) != 1 || strings.Contains(cookies[0].Value, "segredo") || !cookies[0].HttpOnly {
		t.Fatalf("login = %d, cookies = %+v", rec.Code, cookies)
	}
	if rec := pede("GET", "/", "", cookies[0]); rec.Code != 200 || !strings.Contains(rec.Body.String(), "/painel/cpf.js") {
		t.Errorf("GET / com login = %d", rec.Code)
	}
	for _, alvo := range []string{"/api/workspaces", "/api/acompanhamentos", "/painel/cpf.js"} {
		if rec := pede("GET", alvo, "", cookies[0]); rec.Code != 200 {
			t.Errorf("GET %s com login = %d, quer 200", alvo, rec.Code)
		}
	}
	// O /consultar aceita o login do painel no lugar do header.
	if rec := pede("GET", "/consultar?cpf=123", "", cookies[0]); rec.Code != http.StatusBadRequest {
		t.Errorf("/consultar com login = %d, quer 400 (passou da autenticação)", rec.Code)
	}
}

// O injetor real: acha o workspace dono da conversa entre os conectados e
// manda o contexto pelo monitor com a chave dele.
func TestInjetorElevenLabsAchaODono(t *testing.T) {
	proxy.JanelaRecusa = 100 * time.Millisecond
	status := map[string]string{"conv_viva1": "in-progress", "conv_fim01": "done"}
	recebido := make(chan string, 1)
	up := websocket.Upgrader{}
	el := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("xi-api-key") != "sk_dono" { // o outro workspace não conhece a conversa
			http.Error(w, `{"detail":"not found"}`, http.StatusNotFound)
			return
		}
		conv := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/convai/conversations/"), "/")[0]
		if strings.HasSuffix(r.URL.Path, "/monitor") {
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()
			_, data, _ := c.ReadMessage()
			recebido <- conv + " " + string(data)
			c.ReadMessage()
			return
		}
		if status[conv] == "" {
			http.Error(w, `{"detail":"not found"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, 200, map[string]string{"conversation_id": conv, "status": status[conv]})
	}))
	defer el.Close()

	store, _ := workspaces.NewStore(filepath.Join(t.TempDir(), "ws.json"))
	store.Create(workspaces.CreateInput{Name: "GEAP", APIKey: "sk_outro"})
	store.Create(workspaces.CreateInput{Name: "TIM", APIKey: "sk_dono"})
	cfg := config.Config{BaseURL: el.URL, WSBase: config.DeriveWSBase(el.URL)}
	injetar := injetorElevenLabs(cfg, store, elevenlabs.NewClient(el.URL))

	ws, err := injetar(context.Background(), "", "conv_viva1", "Cliente ELEGÍVEL.")
	if err != nil || ws != "TIM" {
		t.Fatalf("workspace = %q, erro = %v", ws, err)
	}
	got := <-recebido
	if !strings.HasPrefix(got, "conv_viva1 ") || !strings.Contains(got, `"contextual_update":"Cliente ELEGÍVEL."`) {
		t.Errorf("monitor recebeu %s", got)
	}

	if _, err := injetar(context.Background(), "", "conv_fim01", "x"); err == nil || !strings.Contains(err.Error(), "done") {
		t.Errorf("conversa encerrada: erro = %v", err)
	}
	if _, err := injetar(context.Background(), "", "conv_nenhum", "x"); err == nil {
		t.Errorf("conversa desconhecida não deu erro")
	}
}

func TestPainelFechadoSemUsuarioESenha(t *testing.T) {
	t.Setenv("WORKSPACES_FILE", filepath.Join(t.TempDir(), "workspaces.json"))
	apiKey, painelUsuario, painelSenha = "chave-api", "", ""
	defer func() { apiKey = "" }()
	mux := montaRotas()
	r := httptest.NewRequest("GET", "/api/workspaces", nil)
	r.Header.Set("X-API-Key", "chave-api")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("painel sem PAINEL_USUARIO/PAINEL_SENHA = %d, quer 503", rec.Code)
	}
}
