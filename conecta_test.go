package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// conectaFalso imita o portal: login com cookie, checkbem, portabilidade,
// propostas e acompanhamento, que fica processando por algumas leituras.
type conectaFalso struct {
	mu          sync.Mutex
	logins      int
	expira      bool   // derruba a sessão uma vez, depois do primeiro login
	statusScore string // como a proposta termina: APROVADO, REPROVADO ou ERRO
	operadora   string
	leituras    int
	propostas   []map[string]any
}

func (f *conectaFalso) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/api/login-local" {
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		if b["login"] != "mariana.ia" || b["senha"] != "segredo" {
			w.WriteHeader(401)
			w.Write([]byte(`{"erro":"Login ou senha inválidos."}`))
			return
		}
		f.logins++
		http.SetCookie(w, &http.Cookie{Name: "conectatn_teste_usuario", Value: "sessao" + string(rune('0'+f.logins)), Path: "/", HttpOnly: true})
		w.Write([]byte(`{"ok":true}`))
		return
	}
	c, err := r.Cookie("conectatn_teste_usuario")
	if err != nil || (f.expira && c.Value == "sessao1") {
		w.WriteHeader(401)
		return
	}
	switch r.URL.Path {
	case "/api/checkbem":
		w.Write([]byte(`{"ok":true,"pessoa":{"cpf":"` + r.URL.Query().Get("cpf") + `","nome":"FULANO DE TAL","sexo":"M","dataNascimento":"1982-03-21","nomeMae":"MARIA DE TAL"}}`))
	case "/api/portabilidade":
		w.Write([]byte(`{"ok":true,"titularidade":{"situacao":"confere","ativa":true,"plano":"pos"},"linha":{"numero":"11987654321","operadora":"` + f.operadora + `","jaPortado":false}}`))
	case "/api/conectatn/v1/propostas":
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		f.propostas = append(f.propostas, b)
		w.WriteHeader(201)
		w.Write([]byte(`{"protocolo_interno":"2026015741","matriz_id":15744,"fila_id":15746,"acao":"CRIADA","status_processo":"NOVO","etapa_atual":"AGUARDANDO_RPA"}`))
	case "/api/conectatn/v1/acompanhamento":
		f.leituras++
		item := map[string]any{
			"id": 15746, "matriz_id": 15744, "protocolo_interno": "2026015741", "cpf_cnpj": "529.982.247-25",
			"usuario_origem_nome": "Mariana IA", "numero_portabilidade": "(11) 98765-4321",
			"status": "EM_ANDAMENTO", "etapa_atual": "AGUARDANDO_RPA", "status_score": nil, "score": nil,
		}
		if f.leituras > 2 {
			item["etapa_atual"], item["status_score"] = "SCORE_FINALIZADO", f.statusScore
			switch f.statusScore {
			case "APROVADO":
				item["status"], item["score"], item["mensagem_score"] = "SUCESSO", 111, "Score aprovado: 111"
			case "REPROVADO":
				item["status"], item["mensagem_score"] = "INSUCESSO", "Score reprovado"
			default:
				item["status"], item["etapa_atual"], item["tipo_falha"] = "INSUCESSO", "ERRO_SCORE", "TECNICO"
				item["mensagem_score"] = "Sua tarefa Ativar Acesso foi pausada automaticamente."
			}
		}
		if r.URL.Query().Get("data_inicio") == "" || r.URL.Query().Get("data_fim") == "" {
			w.WriteHeader(400)
			return
		}
		// A busca do portal é por texto: traz também outra proposta parecida.
		outra := map[string]any{"protocolo_interno": "20260157410", "cpf_cnpj": "529.982.247-25", "status": "SUCESSO", "etapa_atual": "SCORE_FINALIZADO", "status_score": "APROVADO", "score": 999}
		json.NewEncoder(w).Encode(map[string]any{"itens": []any{outra, item}, "tem_mais": false})
	default:
		w.WriteHeader(404)
	}
}

func usaConecta(t *testing.T, f *conectaFalso) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	antigo := conecta
	conecta = novoConecta(srv.URL, "mariana.ia", "segredo")
	t.Cleanup(func() { conecta = antigo })
}

func pedeConsultar(t *testing.T, corpo string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	consultarHandler(rec, httptest.NewRequest(http.MethodPost, "/consultar", strings.NewReader(corpo)))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestConectaFluxoCompleto(t *testing.T) {
	f := &conectaFalso{statusScore: "APROVADO", operadora: "CLARO", expira: true}
	usaConecta(t, f)
	preparaOrquestrador(t, 0)
	url, recebidos, _ := webhookFalso(t)

	code, out := pedeConsultar(t, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"4521","account_id":"3","callback_url":"`+url+`"}`)
	if code != 200 || out["enviado"] != true || out["protocolo"] != "2026015741" {
		t.Fatalf("status %d, resposta %v", code, out)
	}
	// O agente lê os dados cadastrais no mesmo lugar e formato de antes.
	resp := out["consulta"].(map[string]any)["resposta"].(map[string]any)
	if resp["nome"] != "FULANO DE TAL" || resp["data_nascimento"] != "21/03/1982" || resp["nome_mae"] != "MARIA DE TAL" ||
		resp["operadora"] != "CLARO" || resp["titular"] != true || out["via"] != "conecta" {
		t.Errorf("consulta = %v", resp)
	}
	p := recebe(t, recebidos)
	if p.Status != "ELEGIVEL" || p.Score != "111" || p.ConversationID != "4521" || p.AccountID != "3" {
		t.Errorf("callback = %+v", p)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logins != 2 {
		t.Errorf("logins = %d, quer 2 (o primeiro cookie expirou)", f.logins)
	}
	if len(f.propostas) != 1 {
		t.Fatalf("propostas = %d", len(f.propostas))
	}
	pr := f.propostas[0]
	for k, quer := range map[string]any{
		"tipo_fluxo": "SCORE", "cpf_cnpj": "529.982.247-25", "nome_cliente": "FULANO DE TAL", "data_nascimento": "1982-03-21",
		"nome_mae": "MARIA DE TAL", "sexo": "M", "numero_portabilidade": "(11) 98765-4321", "operadora_atual_informada": "CLARO",
		"tem_portabilidade": true,
	} {
		if pr[k] != quer {
			t.Errorf("proposta[%s] = %v, quer %v", k, pr[k], quer)
		}
	}
}

func TestConectaReprovadoEErroTecnico(t *testing.T) {
	for _, c := range []struct{ score, quer string }{{"REPROVADO", "INELEGIVEL"}, {"ERRO", "ERRO"}} {
		t.Run(c.score, func(t *testing.T) {
			cf := usaCache(t)
			usaConecta(t, &conectaFalso{statusScore: c.score, operadora: "VIVO"})
			preparaOrquestrador(t, 0)
			url, recebidos, _ := webhookFalso(t)
			pedeConsultar(t, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"1","callback_url":"`+url+`"}`)
			p := recebe(t, recebidos)
			if p.Status != c.quer {
				t.Fatalf("callback = %+v, quer %s", p, c.quer)
			}
			// Falha técnica não vira "reprovado" guardado para sempre.
			esperaAte(t, func() bool { cf.mu.Lock(); defer cf.mu.Unlock(); return len(cf.log) > 0 })
			cf.mu.Lock()
			_, guardou := cf.resultados["52998224725"]
			cf.mu.Unlock()
			if guardou != (c.score == "REPROVADO") {
				t.Errorf("guardou no banco = %v", guardou)
			}
		})
	}
}

// Sem operadora, a proposta não sai pelo Conecta: o cadastro vai para o
// sistema antigo, que continua de reserva.
func TestConectaSemOperadoraUsaOSistemaAntigo(t *testing.T) {
	f := &conectaFalso{statusScore: "APROVADO", operadora: ""}
	usaConecta(t, f)
	preparaOrquestrador(t, 0)
	antigo := &sistemaComResultados{antes: []string{}, depois: [][]string{{regInsucesso}}}
	code, out := consultaComConversa(t, antigo, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_teste2"}`)
	if code != 200 || out["via"] != "sistema_antigo" || !antigo.enviado || len(f.propostas) != 0 {
		t.Fatalf("status %d, via %v, enviado no antigo %v, propostas %d", code, out["via"], antigo.enviado, len(f.propostas))
	}
	// Os dados do CPF vieram do Conecta, que estava de pé.
	if resp := out["consulta"].(map[string]any)["resposta"].(map[string]any); resp["nome"] != "FULANO DE TAL" {
		t.Errorf("consulta = %v", resp)
	}
	esperaEtapa(t, out["acompanhamento"].(map[string]any)["id"].(string), EtapaConcluido)
}

// Portal fora do ar: tudo vai pelo sistema antigo, como antes do Conecta.
func TestConectaForaDoArUsaOSistemaAntigo(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // endereço sem ninguém escutando
	antigoConecta := conecta
	conecta = novoConecta(srv.URL, "mariana.ia", "segredo")
	t.Cleanup(func() { conecta = antigoConecta })
	preparaOrquestrador(t, 0)
	antigo := &sistemaComResultados{antes: []string{}, depois: [][]string{{regAntigo}}}
	code, out := consultaComConversa(t, antigo, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_teste1"}`)
	if code != 200 || out["via"] != "sistema_antigo" || !antigo.enviado {
		t.Fatalf("status %d, resposta %v", code, out)
	}
	if out["linha"] != nil {
		t.Errorf("linha = %v: com o portal fora do ar não deve tentar a operadora", out["linha"])
	}
	esperaEtapa(t, out["acompanhamento"].(map[string]any)["id"].(string), EtapaConcluido)
}

func TestConectaLoginErrado(t *testing.T) {
	srv := httptest.NewServer(&conectaFalso{})
	defer srv.Close()
	c := novoConecta(srv.URL, "mariana.ia", "errada")
	_, _, err := c.ConsultarCPF(t.Context(), "52998224725")
	if err == nil || !strings.Contains(err.Error(), "Login ou senha inválidos") {
		t.Fatalf("erro = %v", err)
	}
}

func TestConectaResultadoNoFormatoAntigo(t *testing.T) {
	f := &conectaFalso{statusScore: "APROVADO", leituras: 5}
	usaConecta(t, f)
	rec := httptest.NewRecorder()
	resultadoHandler(rec, httptest.NewRequest(http.MethodGet, "/resultado?cpf=52998224725", nil))
	corpo, _ := io.ReadAll(rec.Body)
	for _, trecho := range []string{`"total":2`, `"origem":"sistema"`, `"STATUS DA PROPOSTA":"sucesso"`, `"STATUS RPA":"finalizado"`, `"SCORE LIBERADO":111`, `"PROTOCOLO":"2026015741"`, `"conecta":{`} {
		if !strings.Contains(string(corpo), trecho) {
			t.Errorf("faltou %s em %s", trecho, corpo)
		}
	}
}

func TestLinhaLegada(t *testing.T) {
	casos := []struct{ item, proposta, rpa string }{
		{`{"status":"EM_ANDAMENTO","etapa_atual":"AGUARDANDO_RPA"}`, "N/A", "processando"},
		{`{"status":"SUCESSO","etapa_atual":"SCORE_FINALIZADO","status_score":"APROVADO","score":111}`, "sucesso", "finalizado"},
		{`{"status":"INSUCESSO","etapa_atual":"SCORE_FINALIZADO","status_score":"REPROVADO"}`, "insucesso", "finalizado"},
		{`{"status":"INSUCESSO","etapa_atual":"ERRO_SCORE","status_score":"ERRO","tipo_falha":"TECNICO"}`, "erro", "finalizado"},
		{`{"status":"INSUCESSO","etapa_atual":"SCORE_FINALIZADO","status_score":"OUTRO","tipo_falha":"TECNICO"}`, "erro", "finalizado"},
		{`{"status":"SUCESSO","etapa_atual":"SCORE_FINALIZADO","status_score":"PENDENTE"}`, "erro", "finalizado"}, // nunca elegível sem APROVADO
		{`{"status":"SUCESSO","etapa_atual":"SCORE_FINALIZADO"}`, "erro", "finalizado"},
	}
	for _, c := range casos {
		var l map[string]any
		json.Unmarshal(linhaLegada(json.RawMessage(c.item)), &l)
		if l["STATUS DA PROPOSTA"] != c.proposta || l["STATUS RPA"] != c.rpa {
			t.Errorf("%s -> %v / %v", c.item, l["STATUS DA PROPOSTA"], l["STATUS RPA"])
		}
	}
}
