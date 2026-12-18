package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"consultar-cpf/internal/config"
	"consultar-cpf/internal/elevenlabs"
	"consultar-cpf/internal/proxy"
	"consultar-cpf/internal/server"
	"consultar-cpf/internal/types"
	"consultar-cpf/internal/workspaces"
)

//go:embed web
var webFS embed.FS

const cookieSessao = "painel_sessao"

// Login do painel (env PAINEL_USUARIO e PAINEL_SENHA). Sem os dois o painel fica fechado.
var (
	painelUsuario = os.Getenv("PAINEL_USUARIO")
	painelSenha   = os.Getenv("PAINEL_SENHA")
)

func painelConfigurado() bool { return painelUsuario != "" && painelSenha != "" }

// tokenSessao é o valor do cookie de login: derivado do usuário e da senha,
// nunca eles mesmos. Trocar a senha derruba as sessões abertas.
func tokenSessao() string {
	h := sha256.Sum256([]byte("painel-consultar-cpf:" + painelUsuario + "\x00" + painelSenha))
	return hex.EncodeToString(h[:])
}

// sessaoValida diz se a requisição tem o cookie de login do painel.
func sessaoValida(r *http.Request) bool {
	if !painelConfigurado() {
		return false
	}
	c, err := r.Cookie(cookieSessao)
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(tokenSessao())) == 1
}

// iguais compara em tempo constante, sem revelar pelo tempo onde a diferença está.
func iguais(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// protegido libera o painel, a API do monitor e os WebSockets só com login
// (ou header X-API-Key, quando API_KEY está definida). O painel controla
// chamadas reais, então sem PAINEL_USUARIO e PAINEL_SENHA ele fica fechado.
func protegido(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !painelConfigurado() {
			writeError(w, http.StatusServiceUnavailable, "defina PAINEL_USUARIO e PAINEL_SENHA para usar o painel")
			return
		}
		if sessaoValida(r) ||
			(apiKey != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), []byte(apiKey)) == 1) {
			h.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html") {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		writeError(w, http.StatusUnauthorized, "faça login no painel ou envie o header X-API-Key")
	})
}

var paginaLogin = template.Must(template.New("login").Parse(`<!DOCTYPE html>
<html lang="pt-BR"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Entrar · Consulta CPF + ElevenLabs</title>
<style>
 body{margin:0;min-height:100vh;display:grid;place-items:center;background:#F4F6F9;color:#142B4A;
  font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Helvetica,Arial,sans-serif}
 form{background:#fff;padding:32px;border-radius:18px;width:min(360px,90vw);
  box-shadow:0 8px 28px rgba(20,43,74,.07),0 1px 2px rgba(20,43,74,.04)}
 h1{font-size:20px;margin:0 0 6px} p{margin:0 0 20px;color:#4E607A;font-size:14px}
 label{display:block;font-size:13px;font-weight:600;margin-bottom:6px}
 input{width:100%;box-sizing:border-box;padding:11px 12px;border:1px solid rgba(20,43,74,.15);border-radius:10px;font-size:15px}
 input:focus{outline:2px solid rgba(245,130,32,.5);border-color:#F58220}
 button{margin-top:16px;width:100%;padding:11px;border:0;border-radius:10px;background:#142B4A;color:#fff;font-size:15px;font-weight:600;cursor:pointer}
 button:hover{background:#19355C} .erro{color:#DC2626;font-size:13px;margin:10px 0 0}
</style></head><body>
<form method="post" action="/login">
 <h1>Console Real-Time</h1>
 <p>Consulta de CPF com retorno na conversa da ElevenLabs.</p>
 <label for="usuario">Usuário</label>
 <input id="usuario" name="usuario" autocomplete="username" autofocus required>
 <label for="senha" style="margin-top:12px">Senha</label>
 <input id="senha" name="senha" type="password" autocomplete="current-password" required>
 {{if .}}<p class="erro">{{.}}</p>{{end}}
 <button type="submit">Entrar</button>
</form></body></html>`))

func loginHandler(w http.ResponseWriter, r *http.Request) {
	erro := ""
	if !painelConfigurado() {
		erro = "Defina PAINEL_USUARIO e PAINEL_SENHA no .env do servidor para usar o painel."
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	if r.Method == http.MethodPost && painelConfigurado() {
		okUsuario := iguais(r.FormValue("usuario"), painelUsuario)
		okSenha := iguais(r.FormValue("senha"), painelSenha) // sempre compara os dois
		if okUsuario && okSenha {
			http.SetCookie(w, &http.Cookie{
				Name: cookieSessao, Value: tokenSessao(), Path: "/",
				MaxAge: 12 * 3600, HttpOnly: true, SameSite: http.SameSiteStrictMode,
				Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
			})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		erro = "Usuário ou senha incorretos."
		time.Sleep(time.Second) // freia tentativas em sequência
		w.WriteHeader(http.StatusUnauthorized)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = paginaLogin.Execute(w, erro)
}

func logoutHandler(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieSessao, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// injetorElevenLabs descobre o workspace dono da conversa (quando não veio)
// e envia o contextual_update pelo monitor da conversa.
func injetorElevenLabs(cfg config.Config, store *workspaces.Store, el *elevenlabs.Client) Injetor {
	return func(ctx context.Context, wsID, convID, texto string) (string, error) {
		if cfg.MockMode || strings.HasPrefix(convID, "conv_mock_") {
			return "Mock", nil
		}

		var candidatos []types.Workspace
		if wsID != "" {
			ws, ok := store.GetByID(wsID)
			if !ok {
				return "", fmt.Errorf("workspace %q não encontrado", wsID)
			}
			candidatos = []types.Workspace{ws}
		} else {
			candidatos = store.ListEnabled()
		}
		if len(candidatos) == 0 {
			return "", fmt.Errorf("nenhum workspace da ElevenLabs conectado no painel")
		}

		ws, status, err := donoDaConversa(ctx, el, candidatos, convID)
		if err != nil {
			return "", err
		}
		if status != "" && status != "in-progress" {
			return ws.Name, fmt.Errorf("a conversa não está em andamento (status %q)", status)
		}
		return ws.Name, proxy.InjectContextualUpdate(ctx, cfg.WSBase, ws.APIKey, convID, texto)
	}
}

// donoDaConversa consulta a conversa em cada workspace, em paralelo, e devolve
// o primeiro que a conhece, com o status dela.
func donoDaConversa(ctx context.Context, el *elevenlabs.Client, wss []types.Workspace, convID string) (types.Workspace, string, error) {
	type achado struct {
		ws     types.Workspace
		status string
		err    error
	}
	res := make([]achado, len(wss))
	var wg sync.WaitGroup
	for i, ws := range wss {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, err := el.GetConversationDetail(ctx, ws, convID)
			var det struct {
				Status string `json:"status"`
			}
			if err == nil {
				_ = json.Unmarshal(raw, &det)
			}
			res[i] = achado{ws, det.Status, err}
		}()
	}
	wg.Wait()

	var erros []string
	for _, a := range res {
		if a.err == nil {
			return a.ws, a.status, nil
		}
		erros = append(erros, a.ws.Name+": "+a.err.Error())
	}
	return types.Workspace{}, "", fmt.Errorf("conversa não encontrada nos workspaces conectados (%s)", strings.Join(erros, "; "))
}

func listarAcompanhamentos(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"acompanhamentos": orq.Listar()})
}

func reenviarContexto(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := orq.Obter(id); !ok {
		writeError(w, http.StatusNotFound, "acompanhamento não encontrado")
		return
	}
	if err := orq.EnviarContexto(id); err != nil {
		a, _ := orq.Obter(id)
		writeJSON(w, http.StatusBadGateway, map[string]any{"erro": err.Error(), "acompanhamento": a})
		return
	}
	a, _ := orq.Obter(id)
	writeJSON(w, http.StatusOK, map[string]any{"acompanhamento": a})
}

// montaRotas junta a consulta de CPF, o painel e o monitor da ElevenLabs num mux só.
func montaRotas() *http.ServeMux {
	cfg := config.Load()
	cfg.StaticDir = "" // o painel vem embutido no binário

	store, err := workspaces.NewStore(cfg.WorkspacesFile)
	if err != nil {
		log.Fatalf("erro ao carregar os workspaces de %s: %v", cfg.WorkspacesFile, err)
	}
	if cfg.APIKey != "" {
		store.EnsureEnvSeed(cfg.APIKey)
	}
	el := elevenlabs.NewClient(cfg.BaseURL)
	orq.injetar = injetorElevenLabs(cfg, store, el)
	monitor := server.New(cfg, store, el).Handler()

	web, _ := fs.Sub(webFS, "web")
	arquivos := http.FileServerFS(web)
	semCache := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			h.ServeHTTP(w, r)
		})
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/consultar", consultarHandler)
	mux.HandleFunc("/resultado", resultadoHandler)
	mux.HandleFunc("/login", loginHandler)
	mux.HandleFunc("/logout", logoutHandler)
	mux.Handle("GET /health", monitor)

	mux.Handle("GET /{$}", protegido(semCache(arquivos)))
	mux.Handle("GET /painel/", protegido(semCache(arquivos)))
	mux.Handle("GET /api/acompanhamentos", protegido(http.HandlerFunc(listarAcompanhamentos)))
	mux.Handle("GET /api/desempenho", protegido(http.HandlerFunc(desempenhoHandler)))
	mux.Handle("POST /api/acompanhamentos/{id}/reenviar", protegido(http.HandlerFunc(reenviarContexto)))
	mux.Handle("/", protegido(monitor))

	total, ativos := store.Count()
	log.Printf("monitor ElevenLabs: %d workspaces (%d ativos), mock=%v, arquivo %s", total, ativos, cfg.MockMode, cfg.WorkspacesFile)
	return mux
}

func intervaloEnv(nome string, padrao time.Duration) time.Duration {
	if d, err := time.ParseDuration(getenv(nome, "")); err == nil && d > 0 {
		return d
	}
	return padrao
}
