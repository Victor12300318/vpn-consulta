package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// cacheFalso guarda em memória, com a mesma regra de validade do PostgreSQL.
type cacheFalso struct {
	mu         sync.Mutex
	resultados map[string]ResultadoCPF
	em         map[string]time.Time
	consultas  map[string]json.RawMessage // cpf -> resposta de /api/checkbem
	log        []string
	pontos     []PontoDesempenho
}

func (c *cacheFalso) Desempenho(context.Context, time.Time, time.Time, string) ([]PontoDesempenho, *time.Time, error) {
	return c.pontos, nil, nil
}

func novoCacheFalso() *cacheFalso {
	return &cacheFalso{resultados: map[string]ResultadoCPF{}, em: map[string]time.Time{}, consultas: map[string]json.RawMessage{}}
}

func (c *cacheFalso) BuscarResultado(_ context.Context, cpf string, desde time.Time) (Guardado, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.resultados[cpf]
	if !ok || c.em[cpf].Before(desde) || c.consultas[cpf] == nil {
		return Guardado{}, false, nil
	}
	return Guardado{r, c.em[cpf], c.consultas[cpf]}, true, nil
}

func (c *cacheFalso) SalvarConsulta(_ context.Context, cpf, _, _, _, _ string, resposta json.RawMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.consultas[cpf] = resposta
	return nil
}

func (c *cacheFalso) SalvarResultado(_ context.Context, cpf string, r ResultadoCPF) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resultados[cpf], c.em[cpf] = r, time.Now()
	return nil
}

func (c *cacheFalso) Registrar(_ context.Context, cpf, _, _, origem, desfecho string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.log = append(c.log, cpf+" "+origem+" "+desfecho)
	return nil
}

func usaCache(t *testing.T) *cacheFalso {
	t.Helper()
	antigo := atrasoCallbackCache
	atrasoCallbackCache = 50 * time.Millisecond
	t.Cleanup(func() { atrasoCallbackCache = antigo })
	c := novoCacheFalso()
	definirCache(c)
	t.Cleanup(func() { definirCache(nil) })
	return c
}

func esperaAte(t *testing.T, cond func() bool) {
	t.Helper()
	for fim := time.Now().Add(3 * time.Second); time.Now().Before(fim); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("condição não atingida")
}

// Primeira consulta vai ao sistema e guarda dados e resultado; a segunda, do
// mesmo CPF, sai do banco sem tocar no sistema e ainda dispara o callback.
func TestCacheGuardaEReaproveita(t *testing.T) {
	c := usaCache(t)
	preparaOrquestrador(t, 0)
	url, recebidos, _ := webhookFalso(t)

	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regProcessando}, {regInsucesso}}}
	_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"10","callback_url":"`+url+`"}`)
	if out["origem"] != "sistema" || !sis.enviado {
		t.Fatalf("primeira consulta: %v", out)
	}
	if p := recebe(t, recebidos); p.Status != "INELEGIVEL" {
		t.Fatalf("primeiro callback = %+v", p)
	}
	esperaAte(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, ok := c.resultados["52998224725"]
		return ok && string(c.consultas["52998224725"]) == consultaOK
	})

	sis2 := &sistemaComResultados{}
	code, out := consultaComConversa(t, sis2, `{"cpf":"529.982.247-25","telefone":"11999998888","conversation_id":"11","account_id":"3","callback_url":"`+url+`"}`)
	if code != http.StatusOK || out["origem"] != "cache" || out["enviado"] != true {
		t.Fatalf("segunda consulta: status %d, %v", code, out)
	}
	if sis2.enviado || sis2.leituras != 0 {
		t.Errorf("o sistema foi chamado apesar do cache")
	}
	// Os dados cadastrais vêm no mesmo lugar da consulta normal.
	cons, _ := out["consulta"].(map[string]any)
	if resp, _ := cons["resposta"].(map[string]any); resp["nome"] != "FULANO DE TAL" || resp["nome_mae"] != "MARIA DE TAL" {
		t.Errorf("consulta na resposta do cache = %v", out["consulta"])
	}
	res, _ := out["resultado"].(map[string]any)
	if res["status"] != "INELEGIVEL" || res["motivo"] != "Perfil Pré-Pago. Cliente com pendência financeira na TIM" {
		t.Errorf("resultado na resposta = %v", res)
	}
	p := recebe(t, recebidos)
	if p.Status != "INELEGIVEL" || p.ConversationID != "11" || p.AccountID != "3" {
		t.Errorf("callback do cache = %+v", p)
	}
	esperaAte(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.log) == 2 && c.log[1] == "52998224725 cache INELEGIVEL"
	})
	if c.log[0] != "52998224725 sistema enviado" {
		t.Errorf("log = %v", c.log)
	}
}

// Resultado mais antigo que a validade não é usado: a consulta vai ao sistema.
func TestCacheVencido(t *testing.T) {
	c := usaCache(t)
	preparaOrquestrador(t, 0)
	c.resultados["52998224725"] = ResultadoCPF{Elegivel: true, Score: "90"}
	antiga := validadeCache
	validadeCache = 30 * 24 * time.Hour // o padrão é "sempre"; aqui testa um prazo
	defer func() { validadeCache = antiga }()
	c.em["52998224725"] = time.Now().Add(-validadeCache - time.Hour)

	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regAntigo}}}
	_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321"}`)
	if out["origem"] != "sistema" || !sis.enviado {
		t.Fatalf("usou resultado vencido: %v", out)
	}
	// Mesmo sem destino, com cache ativo o resultado é acompanhado e guardado.
	acp, _ := out["acompanhamento"].(map[string]any)
	if acp == nil {
		t.Fatal("sem acompanhamento com o cache ativo")
	}
	esperaEtapa(t, acp["id"].(string), EtapaConcluido)
	esperaAte(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.resultados["52998224725"].Score == "80"
	})
}

func TestForcarIgnoraCache(t *testing.T) {
	c := usaCache(t)
	preparaOrquestrador(t, 0)
	c.resultados["52998224725"] = ResultadoCPF{Elegivel: true, Score: "90"}
	c.em["52998224725"] = time.Now()
	c.consultas["52998224725"] = json.RawMessage(consultaOK)
	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regAntigo}}}
	_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321","forcar":true}`)
	if out["origem"] != "sistema" || !sis.enviado {
		t.Fatalf("forcar não ignorou o cache: %v", out)
	}
	esperaEtapa(t, out["acompanhamento"].(map[string]any)["id"].(string), EtapaConcluido)
}

func TestGuardavel(t *testing.T) {
	casos := []struct {
		r    ResultadoCPF
		quer bool
	}{
		{ResultadoCPF{StatusProposta: "sucesso"}, true},
		{ResultadoCPF{StatusProposta: "insucesso", Observacao: "Perfil Pré-Pago. Cliente com Restrição noMercado."}, true},
		{ResultadoCPF{StatusProposta: "insucesso", Observacao: "'TIM Vendas 2.0 Street Address' é um campo obrigatório. Informe um valor"}, false},
		{ResultadoCPF{StatusProposta: "insucesso", Observacao: "CPF/CNPJ inválido. Verifique o número informado"}, false},
		{ResultadoCPF{StatusProposta: ""}, false},
	}
	for _, c := range casos {
		if guardavel(c.r) != c.quer {
			t.Errorf("guardavel(%q, %q) = %v", c.r.StatusProposta, c.r.Observacao, !c.quer)
		}
	}
}

func TestLerValidade(t *testing.T) {
	casos := map[string]time.Duration{
		"30d": 30 * 24 * time.Hour, "7d": 7 * 24 * time.Hour, "12h": 12 * time.Hour,
		"sempre": 0, "0": 0, "lixo": 0, "-3d": 0,
	}
	for v, quer := range casos {
		if got := lerValidade(v); got != quer {
			t.Errorf("lerValidade(%q) = %s, quer %s", v, got, quer)
		}
	}
}

// Resultado guardado sem a resposta da consulta não serve: o agente precisa
// do nome. Vai ao sistema.
func TestCacheSemDadosCadastraisVaiAoSistema(t *testing.T) {
	c := usaCache(t)
	preparaOrquestrador(t, 0)
	c.resultados["52998224725"] = ResultadoCPF{Elegivel: true, Score: "90"}
	c.em["52998224725"] = time.Now()
	sis := &sistemaComResultados{antes: []string{}, depois: [][]string{{regAntigo}}}
	_, out := consultaComConversa(t, sis, `{"cpf":"52998224725","telefone":"11987654321"}`)
	if out["origem"] != "sistema" {
		t.Fatalf("usou cache sem dados cadastrais: %v", out)
	}
	esperaEtapa(t, out["acompanhamento"].(map[string]any)["id"].(string), EtapaConcluido)
}

// O callback de um acerto do cache espera o atraso configurado.
func TestCacheAtrasaCallback(t *testing.T) {
	c := usaCache(t)
	preparaOrquestrador(t, 0)
	atrasoCallbackCache = 300 * time.Millisecond
	c.resultados["52998224725"] = ResultadoCPF{Elegivel: true, StatusProposta: "sucesso", Score: "90"}
	c.em["52998224725"] = time.Now()
	c.consultas["52998224725"] = json.RawMessage(consultaOK)
	url, recebidos, _ := webhookFalso(t)
	inicio := time.Now()
	consultaComConversa(t, &sistemaComResultados{}, `{"cpf":"52998224725","telefone":"11987654321","conversation_id":"9","callback_url":"`+url+`"}`)
	p := recebe(t, recebidos)
	if espera := time.Since(inicio); espera < 300*time.Millisecond || p.Status != "ELEGIVEL" {
		t.Errorf("callback em %s (quer >= 300ms), payload %+v", espera, p)
	}
}

// O sistema limpa /api/results; o resultado guardado responde no lugar dele.
func TestResultadoUsaOBancoQuandoOSistemaApagou(t *testing.T) {
	c := usaCache(t)
	reg := json.RawMessage(`{"CPF ENVIADO":"52998224725","SCORE LIBERADO":90.0,"STATUS DA PROPOSTA":"sucesso","STATUS RPA":"finalizado"}`)
	c.resultados["52998224725"] = ResultadoCPF{Elegivel: true, StatusProposta: "sucesso", Score: "90", Registro: reg}
	c.em["52998224725"] = time.Date(2026, 12, 21, 17, 20, 12, 0, time.UTC)
	c.consultas["52998224725"] = json.RawMessage(consultaOK)

	// Lista do sistema sem o CPF: vem do banco, com o registro original.
	code, corpo := chamaResultado(t, `[{"CPF ENVIADO":"11144477735"}]`, 200, "/resultado?cpf=52998224725")
	var out struct {
		Origem     string            `json:"origem"`
		Total      int               `json:"total"`
		ObtidoEm   time.Time         `json:"obtido_em"`
		Resultados []json.RawMessage `json:"resultados"`
	}
	json.Unmarshal([]byte(corpo), &out)
	if code != 200 || out.Origem != "cache" || out.Total != 1 || string(out.Resultados[0]) != string(reg) || out.ObtidoEm.Day() != 21 {
		t.Fatalf("status %d, corpo %s", code, corpo)
	}

	// Sistema fora do ar: também responde com o guardado.
	if code, corpo := chamaResultado(t, "falhou", 500, "/resultado?cpf=52998224725"); code != 200 || !strings.Contains(corpo, `"origem":"cache"`) {
		t.Errorf("sistema fora: status %d, corpo %s", code, corpo)
	}

	// CPF ainda na lista: vale o que o sistema diz.
	code, corpo = chamaResultado(t, listaResultados, 200, "/resultado?cpf=52998224725")
	if code != 200 || !strings.Contains(corpo, `"origem":"sistema"`) || !strings.Contains(corpo, `"QUEM ENVIOU":"Mariana"`) {
		t.Errorf("CPF na lista: status %d, corpo %s", code, corpo)
	}

	// Nem no sistema nem no banco: lista vazia, como antes.
	if code, corpo := chamaResultado(t, `[]`, 200, "/resultado?cpf=39053344705"); code != 200 || !strings.Contains(corpo, `"total":0`) || !strings.Contains(corpo, `"origem":"sistema"`) {
		t.Errorf("sem nada: status %d, corpo %s", code, corpo)
	}
}
