package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAvaliaRegistro(t *testing.T) {
	casos := []struct {
		nome, registro  string
		final, elegivel bool
		texto           string
	}{
		{"processando", `{"STATUS RPA":"processando","STATUS DA PROPOSTA":"N/A","SCORE LIBERADO":"N/A"}`, false, false, ""},
		{"sucesso", `{"STATUS RPA":"finalizado","STATUS DA PROPOSTA":"sucesso","SCORE LIBERADO":90.0,"OBSERVAÇÕES DO SISTEMA":"N/A"}`,
			true, true, "Resultado da consulta de CPF do cliente: ELEGÍVEL. Score liberado: 90."},
		{"insucesso com motivo", `{"STATUS RPA":"finalizado","STATUS DA PROPOSTA":"insucesso","SCORE LIBERADO":"N/A","OBSERVAÇÕES DO SISTEMA":"Perfil Pré-Pago. Cliente com Restrição noMercado."}`,
			true, false, "Resultado da consulta de CPF do cliente: INELEGÍVEL. Motivo informado pelo sistema: Perfil Pré-Pago. Cliente com Restrição noMercado."},
		{"insucesso com score", `{"STATUS RPA":"finalizado","STATUS DA PROPOSTA":"insucesso","SCORE LIBERADO":14.0,"OBSERVAÇÕES DO SISTEMA":"N/A"}`,
			true, false, "Resultado da consulta de CPF do cliente: INELEGÍVEL."},
		{"N/A finalizado", `{"STATUS RPA":"finalizado","STATUS DA PROPOSTA":"N/A","SCORE LIBERADO":"N/A"}`,
			true, false, "Resultado da consulta de CPF do cliente: INELEGÍVEL."},
	}
	for _, c := range casos {
		final, res := avaliaRegistro(json.RawMessage(c.registro))
		if final != c.final {
			t.Errorf("%s: final = %v, quer %v", c.nome, final, c.final)
			continue
		}
		if !final {
			continue
		}
		if res.Elegivel != c.elegivel || textoContexto(res) != c.texto {
			t.Errorf("%s: elegivel = %v, texto = %q; quer %v, %q", c.nome, res.Elegivel, textoContexto(res), c.elegivel, c.texto)
		}
	}
}

// sistemaComResultados simula o sistema inteiro: consulta, envio e uma lista
// de resultados que muda depois do envio.
type sistemaComResultados struct {
	mu        sync.Mutex
	antes     []string // registros do CPF antes do envio
	depois    [][]string
	leituras  int // leituras feitas depois do envio
	enviado   bool
	falhaList bool
}

func (s *sistemaComResultados) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Path {
	case "/api/checkbem":
		w.Write([]byte(consultaOK))
	case "/api/submit":
		s.enviado = true
		w.Write([]byte(`{"ok":true}`))
	case "/api/results":
		if s.falhaList {
			w.WriteHeader(500)
			return
		}
		lista := s.antes
		if s.enviado {
			i := min(s.leituras, len(s.depois)-1)
			lista = s.depois[i]
			s.leituras++
		}
		// Um registro de outro CPF sempre presente, para garantir o filtro.
		todos := append([]string{`{"CPF ENVIADO":"11144477735","STATUS RPA":"finalizado","STATUS DA PROPOSTA":"sucesso","SCORE LIBERADO":50.0}`}, lista...)
		w.Write([]byte("[" + strings.Join(todos, ",") + "]"))
	}
}

type injecao struct{ ws, conv, texto string }

// preparaOrquestrador troca o orq global por um rápido, com injetor falso.
func preparaOrquestrador(t *testing.T, falhas int) (*[]injecao, *sync.Mutex) {
	t.Helper()
	var (
		mu       sync.Mutex
		injecoes []injecao
	)
	antigo := orq
	orq = novoOrquestrador(func(ctx context.Context, cpf string) ([]json.RawMessage, error) {
		regs, _, err := buscaRegistros(ctx, cpf)
		return regs, err
	}, func(ctx context.Context, ws, conv, texto string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		injecoes = append(injecoes, injecao{ws, conv, texto})
		if len(injecoes) <= falhas {
			return "", errFalso
		}
		return "TIM", nil
	}, 5*time.Millisecond, 2*time.Second)
	t.Cleanup(func() { orq = antigo })
	return &injecoes, &mu
}

var errFalso = errors.New("monitoramento desativado")

func esperaEtapa(t *testing.T, id string, etapas ...string) Acompanhamento {
	t.Helper()
	fim := time.Now().Add(3 * time.Second)
	for time.Now().Before(fim) {
		a, _ := orq.Obter(id)
		for _, e := range etapas {
			if a.Etapa == e {
				return a
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	a, _ := orq.Obter(id)
	t.Fatalf("etapa = %q, quer uma de %v (eventos: %+v)", a.Etapa, etapas, a.Eventos)
	return a
}

func consultaComConversa(t *testing.T, sis http.Handler, corpo string) (int, map[string]any) {
	t.Helper()
	up := httptest.NewServer(sis)
	t.Cleanup(up.Close)
	antigo := upstreamURL
	upstreamURL = up.URL
	t.Cleanup(func() { upstreamURL = antigo })

	rec := httptest.NewRecorder()
	consultarHandler(rec, httptest.NewRequest(http.MethodPost, "/consultar", strings.NewReader(corpo)))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

const (
	regAntigo      = `{"CPF ENVIADO":"52998224725","STATUS RPA":"finalizado","STATUS DA PROPOSTA":"sucesso","SCORE LIBERADO":80.0,"OBSERVAÇÕES DO SISTEMA":"N/A"}`
	regProcessando = `{"CPF ENVIADO":"52998224725","STATUS RPA":"processando","STATUS DA PROPOSTA":"N/A","SCORE LIBERADO":"N/A","OBSERVAÇÕES DO SISTEMA":"N/A"}`
	regInsucesso   = `{"CPF ENVIADO":"52998224725","STATUS RPA":"finalizado","STATUS DA PROPOSTA":"insucesso","SCORE LIBERADO":"N/A","OBSERVAÇÕES DO SISTEMA":"Perfil Pré-Pago. Cliente com pendência financeira na TIM"}`
)

// O CPF já tem um registro antigo "sucesso": o resultado injetado tem de ser o
// registro novo ("insucesso"), e só depois que ele sai de "processando".
func TestConsultarComConversaInjetaRegistroNovo(t *testing.T) {
	injecoes, mu := preparaOrquestrador(t, 0)
	sis := &sistemaComResultados{
		antes: []string{regAntigo},
		depois: [][]string{
			{regAntigo},                 // o sistema ainda não registrou
			{regAntigo, regProcessando}, // registrou e está processando
			{regAntigo, regProcessando},
			{regAntigo, regInsucesso}, // finalizou
		},
	}
	code, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_01abcdef"}`)
	if code != 200 || out["enviado"] != true {
		t.Fatalf("status = %d, resposta = %v", code, out)
	}
	acp, _ := out["acompanhamento"].(map[string]any)
	id, _ := acp["id"].(string)
	if id == "" || acp["etapa"] != EtapaAguardando {
		t.Fatalf("acompanhamento na resposta = %v", out["acompanhamento"])
	}

	a := esperaEtapa(t, id, EtapaConcluido)
	if a.Resultado == nil || a.Resultado.Elegivel || a.Workspace != "TIM" {
		t.Fatalf("resultado = %+v, workspace = %q", a.Resultado, a.Workspace)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*injecoes) != 1 {
		t.Fatalf("injeções = %d, quer 1", len(*injecoes))
	}
	got := (*injecoes)[0]
	quer := "Resultado da consulta de CPF do cliente: INELEGÍVEL. Motivo informado pelo sistema: Perfil Pré-Pago. Cliente com pendência financeira na TIM."
	if got.conv != "conv_01abcdef" || got.texto != quer {
		t.Errorf("injeção = %+v\nquer texto %q", got, quer)
	}
}

func TestConsultarSemConversaNaoAcompanha(t *testing.T) {
	preparaOrquestrador(t, 0)
	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{}}}
	code, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321"}`)
	if code != 200 || out["acompanhamento"] != nil || len(orq.Listar()) != 0 {
		t.Fatalf("status = %d, resposta = %v, acompanhamentos = %d", code, out, len(orq.Listar()))
	}
	if sis.leituras != 0 {
		t.Errorf("leu /api/results %d vezes sem conversation_id", sis.leituras)
	}
}

func TestConsultarConversationIDInvalido(t *testing.T) {
	preparaOrquestrador(t, 0)
	sis := &sistemaComResultados{}
	code, _ := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv inválida/../"}`)
	if code != 400 || sis.enviado {
		t.Fatalf("status = %d, enviado = %v; quer 400 sem envio", code, sis.enviado)
	}
}

// Sem conseguir ler os resultados antes do envio não há como separar o
// registro novo: o cadastro segue, mas o acompanhamento fica em erro.
func TestConsultarSemLeituraPreviaNaoInjeta(t *testing.T) {
	injecoes, _ := preparaOrquestrador(t, 0)
	sis := &sistemaComResultados{falhaList: true}
	code, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_01abcdef"}`)
	if code != 200 || !sis.enviado {
		t.Fatalf("status = %d, enviado = %v", code, sis.enviado)
	}
	acp := out["acompanhamento"].(map[string]any)
	if acp["etapa"] != EtapaErro || len(*injecoes) != 0 {
		t.Fatalf("acompanhamento = %v, injeções = %d", acp, len(*injecoes))
	}
}

func TestEnvioRepeteQuandoInjecaoFalha(t *testing.T) {
	injecoes, mu := preparaOrquestrador(t, 2) // falha 2 vezes, acerta na 3ª
	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regAntigo}}}
	_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_01abcdef"}`)
	id := out["acompanhamento"].(map[string]any)["id"].(string)
	a := esperaEtapa(t, id, EtapaConcluido, EtapaFalhaInjecao)
	mu.Lock()
	defer mu.Unlock()
	if a.Etapa != EtapaConcluido || len(*injecoes) != 3 || !a.Resultado.Elegivel {
		t.Fatalf("etapa = %s, injeções = %d, resultado = %+v", a.Etapa, len(*injecoes), a.Resultado)
	}
	if !strings.Contains(a.Contexto, "ELEGÍVEL. Score liberado: 80.") {
		t.Errorf("contexto = %q", a.Contexto)
	}
}

func TestSemResultadoNoPrazo(t *testing.T) {
	injecoes, _ := preparaOrquestrador(t, 0)
	orq.prazo = 60 * time.Millisecond
	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regProcessando}}}
	_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_01abcdef"}`)
	id := out["acompanhamento"].(map[string]any)["id"].(string)
	esperaEtapa(t, id, EtapaSemResultado)
	if len(*injecoes) != 0 {
		t.Errorf("injetou sem resultado: %d", len(*injecoes))
	}
}

// O sistema real guarda uma linha por CPF: num reenvio, a mesma linha passa a
// "processando" e volta finalizada, às vezes com o mesmo resultado de antes.
func TestCPFRepetidoAtualizaAMesmaLinha(t *testing.T) {
	regInsucessoAntigo := strings.Replace(regInsucesso, `"STATUS RPA"`, `"TEMPO EM PROCESSAMENTO":"Finalizado (s/duracao)","STATUS RPA"`, 1)
	casos := []struct {
		nome   string
		antes  string
		depois [][]string
		quer   string // trecho do contexto injetado
	}{
		{"resultado muda", regAntigo, [][]string{{regAntigo}, {regAntigo}, {regInsucesso}}, "INELEGÍVEL"},
		{"mesmo resultado depois de processar", regInsucessoAntigo,
			[][]string{{regInsucessoAntigo}, {regInsucessoAntigo}, {regProcessando}, {strings.Replace(regProcessando, `"N/A","OBS`, `"N/A","TEMPO EM PROCESSAMENTO":"00:00:09","OBS`, 1)}, {regInsucessoAntigo}},
			"INELEGÍVEL"},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			injecoes, mu := preparaOrquestrador(t, 0)
			sis := &sistemaComResultados{antes: []string{c.antes}, depois: c.depois}
			_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_01abcdef"}`)
			id := out["acompanhamento"].(map[string]any)["id"].(string)
			esperaEtapa(t, id, EtapaConcluido)
			mu.Lock()
			defer mu.Unlock()
			sis.mu.Lock()
			defer sis.mu.Unlock()
			if len(*injecoes) != 1 || !strings.Contains((*injecoes)[0].texto, c.quer) {
				t.Fatalf("injeções = %+v", *injecoes)
			}
			if sis.leituras < len(c.depois) {
				t.Errorf("injetou após %d leituras, antes de o sistema terminar (%d)", sis.leituras, len(c.depois))
			}
		})
	}
}

// Linha igual à de antes e nenhum "processando": não é resultado novo.
func TestLinhaInalteradaNaoInjeta(t *testing.T) {
	injecoes, _ := preparaOrquestrador(t, 0)
	orq.prazo = 80 * time.Millisecond
	sis := &sistemaComResultados{antes: []string{regAntigo}, depois: [][]string{{regAntigo}}}
	_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"conv_01abcdef"}`)
	esperaEtapa(t, out["acompanhamento"].(map[string]any)["id"].(string), EtapaSemResultado)
	if len(*injecoes) != 0 {
		t.Fatalf("injetou o resultado antigo")
	}
}

// webhookFalso recebe os POSTs do callback.
func webhookFalso(t *testing.T) (string, chan PayloadCallback, chan string) {
	t.Helper()
	recebidos, tokens := make(chan PayloadCallback, 4), make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p PayloadCallback
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&p) != nil {
			t.Errorf("callback inesperado: %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		tokens <- r.Header.Get("X-Callback-Token")
		recebidos <- p
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/webhook/resultado-cpf", recebidos, tokens
}

func recebe[T any](t *testing.T, c chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("callback não chegou")
	}
	var zero T
	return zero
}

// Com callback_url, o resultado vai ao webhook com os IDs do Chatwoot ecoados
// e nada é injetado na ElevenLabs.
func TestCallbackChatwoot(t *testing.T) {
	injecoes, _ := preparaOrquestrador(t, 0)
	tokenCallback = "tok-123"
	defer func() { tokenCallback = "" }()
	url, recebidos, tokens := webhookFalso(t)
	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regProcessando}, {regInsucesso}}}
	code, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"4521","account_id":"3","callback_url":"`+url+`"}`)
	if code != 200 {
		t.Fatalf("status = %d, resposta = %v", code, out)
	}
	p := recebe(t, recebidos)
	if tok := recebe(t, tokens); tok != "tok-123" {
		t.Errorf("X-Callback-Token = %q", tok)
	}
	if p.ConversationID != "4521" || p.AccountID != "3" || p.Status != "INELEGIVEL" || p.Score != "" ||
		p.Motivo != "Perfil Pré-Pago. Cliente com pendência financeira na TIM" || !strings.Contains(p.Mensagem, "INELEGÍVEL") {
		t.Errorf("payload = %+v", p)
	}
	id := out["acompanhamento"].(map[string]any)["id"].(string)
	a := esperaEtapa(t, id, EtapaConcluido)
	if !a.EntregueCallback || len(*injecoes) != 0 {
		t.Errorf("entregue = %v, injeções na ElevenLabs = %d", a.EntregueCallback, len(*injecoes))
	}
}

func TestCallbackElegivelEPrazoEsgotado(t *testing.T) {
	preparaOrquestrador(t, 0)
	url, recebidos, _ := webhookFalso(t)
	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regAntigo}}}
	consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"77","callback_url":"`+url+`"}`)
	if p := recebe(t, recebidos); p.Status != "ELEGIVEL" || p.Score != "80" || p.ConversationID != "77" {
		t.Errorf("elegível: payload = %+v", p)
	}

	orq.prazo = 60 * time.Millisecond
	sis = &sistemaComResultados{antes: []string{}, depois: [][]string{{regProcessando}}}
	consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"78","callback_url":"`+url+`"}`)
	if p := recebe(t, recebidos); p.Status != "ERRO" || p.ConversationID != "78" || p.Motivo == "" {
		t.Errorf("prazo esgotado: payload = %+v", p)
	}
}

func TestCallbackURLInvalida(t *testing.T) {
	preparaOrquestrador(t, 0)
	for _, u := range []string{"http://n8n.exemplo.com/webhook", "ftp://x", "nada"} {
		sis := &sistemaComResultados{}
		code, _ := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"1","callback_url":"`+u+`"}`)
		if code != 400 || sis.enviado {
			t.Errorf("callback_url %q: status = %d, enviado = %v", u, code, sis.enviado)
		}
	}
	t.Setenv("CALLBACK_HOSTS", "projetos.n8n.hdstec.com.br")
	if validaCallback("https://projetos.n8n.hdstec.com.br/webhook/x") != nil || validaCallback("https://outro.com/webhook") == nil {
		t.Errorf("CALLBACK_HOSTS não foi respeitado")
	}
}
