package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCPFValido(t *testing.T) {
	casos := map[string]bool{
		"52998224725": true,  // CPF de exemplo com dígitos corretos
		"11144477735": true,  // idem
		"52998224726": false, // segundo dígito verificador errado
		"52998224715": false, // primeiro dígito verificador errado
		"00000000000": false, // sequência repetida
		"11111111111": false, // sequência repetida
		"1234567890":  false, // 10 dígitos
		"":            false,
	}
	for cpf, quer := range casos {
		if got := cpfValido(cpf); got != quer {
			t.Errorf("cpfValido(%q) = %v, quer %v", cpf, got, quer)
		}
	}
}

func TestNormalizaTelefone(t *testing.T) {
	casos := []struct {
		entrada, quer string
		ok            bool
	}{
		{"11987654321", "11987654321", true},
		{"(11) 98765-4321", "11987654321", true},
		{"+55 11 98765-4321", "11987654321", true},
		{"5511987654321", "11987654321", true},
		{"011987654321", "11987654321", true},
		{"1187654321", "", false},   // 10 dígitos, sem o 9
		{"11887654321", "", false},  // terceiro dígito não é 9
		{"01987654321", "", false},  // DDD começando com 0
		{"10987654321", "", false},  // DDD terminando com 0
		{"119876543211", "", false}, // 12 dígitos
		{"", "", false},
	}
	for _, c := range casos {
		got, ok := normalizaTelefone(c.entrada)
		if got != c.quer || ok != c.ok {
			t.Errorf("normalizaTelefone(%q) = %q, %v; quer %q, %v", c.entrada, got, ok, c.quer, c.ok)
		}
	}
}

// Lista no mesmo formato de /api/results, com CPFs fictícios.
const listaResultados = `[
    {
        "CPF ENVIADO": "52998224725",
        "QUEM ENVIOU": "Mariana",
        "SCORE LIBERADO": "N/A",
        "STATUS DA PROPOSTA": "insucesso",
        "STATUS RPA": "finalizado"
    },
    {
        "CPF ENVIADO": "11144477735",
        "QUEM ENVIOU": "MT",
        "SCORE LIBERADO": 90.0,
        "STATUS DA PROPOSTA": "sucesso",
        "STATUS RPA": "finalizado"
    },
    {
        "CPF ENVIADO": "111.444.777-35",
        "QUEM ENVIOU": "outro",
        "SCORE LIBERADO": "N/A",
        "STATUS DA PROPOSTA": "insucesso",
        "STATUS RPA": "finalizado"
    }
]`

func chamaResultado(t *testing.T, corpoUpstream string, statusUpstream int, alvo string) (int, string) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/results" {
			t.Errorf("caminho chamado no serviço = %q, quer /api/results", r.URL.Path)
		}
		w.WriteHeader(statusUpstream)
		w.Write([]byte(corpoUpstream))
	}))
	defer up.Close()

	antigo := upstreamURL
	upstreamURL = up.URL
	defer func() { upstreamURL = antigo }()

	rec := httptest.NewRecorder()
	resultadoHandler(rec, httptest.NewRequest(http.MethodGet, alvo, nil))
	return rec.Code, rec.Body.String()
}

func TestResultadoFiltraPorCPF(t *testing.T) {
	code, corpo := chamaResultado(t, listaResultados, 200, "/resultado?cpf=111.444.777-35")
	if code != 200 {
		t.Fatalf("status = %d, corpo = %s", code, corpo)
	}
	var out struct {
		CPF        string            `json:"cpf"`
		Total      int               `json:"total"`
		Resultados []json.RawMessage `json:"resultados"`
	}
	if err := json.Unmarshal([]byte(corpo), &out); err != nil {
		t.Fatal(err)
	}
	if out.CPF != "11144477735" || out.Total != 2 || len(out.Resultados) != 2 {
		t.Fatalf("resposta = %s", corpo)
	}
	// O valor volta como veio (só o espaçamento muda): 90.0 não pode virar 90.
	if !strings.Contains(string(out.Resultados[0]), `"SCORE LIBERADO":90.0`) {
		t.Errorf("registro alterado: %s", out.Resultados[0])
	}
	if strings.Contains(corpo, "52998224725") {
		t.Errorf("vazou registro de outro CPF: %s", corpo)
	}
}

func TestResultadoSemRegistro(t *testing.T) {
	code, corpo := chamaResultado(t, listaResultados, 200, "/resultado?cpf=39053344705")
	if code != 200 || !strings.Contains(corpo, `"total":0`) || !strings.Contains(corpo, `"resultados":[]`) {
		t.Fatalf("status = %d, corpo = %s", code, corpo)
	}
}

func TestResultadoErros(t *testing.T) {
	casos := []struct {
		nome, corpo, alvo string
		statusUp, quer    int
	}{
		{"cpf curto", listaResultados, "/resultado?cpf=123", 200, 400},
		{"sem cpf", listaResultados, "/resultado", 200, 400},
		{"serviço com erro", "falhou", "/resultado?cpf=52998224725", 500, 502},
		{"resposta não é lista", `{"erro":"x"}`, "/resultado?cpf=52998224725", 200, 502},
	}
	for _, c := range casos {
		if code, corpo := chamaResultado(t, c.corpo, c.statusUp, c.alvo); code != c.quer {
			t.Errorf("%s: status = %d, quer %d (corpo %s)", c.nome, code, c.quer, corpo)
		}
	}
}

func TestResultadoExigeChave(t *testing.T) {
	apiKey = "segredo"
	defer func() { apiKey = "" }()
	if code, _ := chamaResultado(t, listaResultados, 200, "/resultado?cpf=52998224725"); code != 401 {
		t.Errorf("sem header: status = %d, quer 401", code)
	}
}

// Resposta de /api/checkbem no formato real, com dados fictícios.
const consultaOK = `{"nome": "FULANO DE TAL", "data_nascimento": "01/02/1990", "nome_mae": "MARIA DE TAL"}`

type sistemaFalso struct {
	statusConsulta int
	corpoConsulta  string
	statusEnvio    int
	corpoEnvio     string

	envios      int
	corpoRecebe string
	headers     http.Header
}

// chamaConsultar roda o /consultar contra um sistema falso e devolve status e corpo.
func chamaConsultar(t *testing.T, sis *sistemaFalso, metodo, alvo, corpo string) (int, string) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/checkbem":
			w.WriteHeader(sis.statusConsulta)
			w.Write([]byte(sis.corpoConsulta))
		case "/api/submit":
			sis.envios++
			b, _ := io.ReadAll(r.Body)
			sis.corpoRecebe = string(b)
			sis.headers = r.Header.Clone()
			if r.Method != http.MethodPost {
				t.Errorf("método do envio = %s, quer POST", r.Method)
			}
			if sis.statusEnvio == 0 { // simula queda da conexão sem resposta
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close()
				return
			}
			w.WriteHeader(sis.statusEnvio)
			w.Write([]byte(sis.corpoEnvio))
		default:
			t.Errorf("caminho inesperado no sistema: %s", r.URL.Path)
		}
	}))
	defer up.Close()

	antigo := upstreamURL
	upstreamURL = up.URL
	defer func() { upstreamURL = antigo }()

	rec := httptest.NewRecorder()
	consultarHandler(rec, httptest.NewRequest(metodo, alvo, strings.NewReader(corpo)))
	return rec.Code, rec.Body.String()
}

func TestConsultarEnviaCadastro(t *testing.T) {
	sis := &sistemaFalso{statusConsulta: 200, corpoConsulta: consultaOK, statusEnvio: 200, corpoEnvio: `{"ok": true}`}
	code, corpo := chamaConsultar(t, sis, http.MethodGet, "/consultar?cpf=529.982.247-25&telefone=(11)%2098765-4321", "")
	if code != 200 {
		t.Fatalf("status = %d, corpo = %s", code, corpo)
	}
	if sis.envios != 1 {
		t.Fatalf("envios = %d, quer 1", sis.envios)
	}
	quer := `{"cpf_consulta":"52998224725","nome_consulta":"FULANO DE TAL","nasc_consulta":"01/02/1990","mae_consulta":"MARIA DE TAL","telefone_mailing":"11987654321","colaborador":"Mariana","supervisao":"Idalina"}`
	if got := strings.TrimSpace(sis.corpoRecebe); got != quer {
		t.Errorf("corpo enviado:\n got  %s\n quer %s", got, quer)
	}
	if ct := sis.headers.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type do envio = %q", ct)
	}
	if o := sis.headers.Get("Origin"); !strings.HasPrefix(o, "http://127.0.0.1") {
		t.Errorf("Origin do envio = %q", o)
	}
	for _, trecho := range []string{`"enviado":true`, `"telefone":"11987654321"`, `"envio":{"resposta":{"ok":true},"status":200}`, `"nome":"FULANO DE TAL"`} {
		if !strings.Contains(corpo, trecho) {
			t.Errorf("resposta sem %s: %s", trecho, corpo)
		}
	}
}

func TestConsultarPorPOST(t *testing.T) {
	sis := &sistemaFalso{statusConsulta: 200, corpoConsulta: consultaOK, statusEnvio: 201, corpoEnvio: "recebido"}
	code, corpo := chamaConsultar(t, sis, http.MethodPost, "/consultar", `{"cpf": "52998224725", "telefone": "+55 11 98765-4321"}`)
	// Resposta do envio que não é JSON volta como texto, sem quebrar a saída.
	if code != 200 || sis.envios != 1 || !strings.Contains(corpo, `"resposta":"recebido"`) {
		t.Fatalf("status = %d, envios = %d, corpo = %s", code, sis.envios, corpo)
	}
	if !strings.Contains(sis.corpoRecebe, `"telefone_mailing":"11987654321"`) {
		t.Errorf("telefone enviado fora do formato: %s", sis.corpoRecebe)
	}
}

func TestConsultarNaoEnvia(t *testing.T) {
	ok := sistemaFalso{statusConsulta: 200, corpoConsulta: consultaOK, statusEnvio: 200, corpoEnvio: `{}`}
	casos := []struct {
		nome, alvo    string
		consulta      string
		statusConsult int
		quer          int
	}{
		{"cpf com dígito errado", "/consultar?cpf=52998224726&telefone=11987654321", consultaOK, 200, 400},
		{"sem telefone", "/consultar?cpf=52998224725", consultaOK, 200, 400},
		{"telefone fixo", "/consultar?cpf=52998224725&telefone=1133334444", consultaOK, 200, 400},
		{"telefone sem o 9", "/consultar?cpf=52998224725&telefone=11887654321", consultaOK, 200, 400},
		{"consulta com erro", "/consultar?cpf=52998224725&telefone=11987654321", `{"erro": "x"}`, 500, 422},
		{"consulta sem nome da mãe", "/consultar?cpf=52998224725&telefone=11987654321", `{"nome": "FULANO", "data_nascimento": "01/02/1990", "nome_mae": ""}`, 200, 422},
		{"consulta com campo nulo", "/consultar?cpf=52998224725&telefone=11987654321", `{"nome": null, "data_nascimento": "01/02/1990", "nome_mae": "MARIA"}`, 200, 422},
		{"consulta não é JSON", "/consultar?cpf=52998224725&telefone=11987654321", `<html>erro</html>`, 200, 422},
	}
	for _, c := range casos {
		sis := ok
		sis.corpoConsulta, sis.statusConsulta = c.consulta, c.statusConsult
		code, corpo := chamaConsultar(t, &sis, http.MethodGet, c.alvo, "")
		if code != c.quer {
			t.Errorf("%s: status = %d, quer %d (corpo %s)", c.nome, code, c.quer, corpo)
		}
		if sis.envios != 0 {
			t.Errorf("%s: enviou %d cadastro(s), não devia enviar", c.nome, sis.envios)
		}
		if code == 422 && !strings.Contains(corpo, `"enviado":false`) {
			t.Errorf("%s: resposta sem enviado=false: %s", c.nome, corpo)
		}
	}
}

func TestConsultarEnvioRecusado(t *testing.T) {
	sis := &sistemaFalso{statusConsulta: 200, corpoConsulta: consultaOK, statusEnvio: 500, corpoEnvio: `{"detail": "falhou"}`}
	code, corpo := chamaConsultar(t, sis, http.MethodGet, "/consultar?cpf=52998224725&telefone=11987654321", "")
	if code != http.StatusFailedDependency || sis.envios != 1 {
		t.Fatalf("status = %d, envios = %d, corpo = %s", code, sis.envios, corpo)
	}
	if !strings.Contains(corpo, `"enviado":false`) || !strings.Contains(corpo, `"detail":"falhou"`) {
		t.Errorf("resposta = %s", corpo)
	}
}

func TestConsultarExigeChave(t *testing.T) {
	apiKey = "segredo"
	defer func() { apiKey = "" }()
	sis := &sistemaFalso{statusConsulta: 200, corpoConsulta: consultaOK, statusEnvio: 200, corpoEnvio: `{}`}
	code, _ := chamaConsultar(t, sis, http.MethodGet, "/consultar?cpf=52998224725&telefone=11987654321", "")
	if code != 401 || sis.envios != 0 {
		t.Errorf("status = %d, envios = %d; quer 401 e nenhum envio", code, sis.envios)
	}
}

func TestConsultarEnvioSemResposta(t *testing.T) {
	sis := &sistemaFalso{statusConsulta: 200, corpoConsulta: consultaOK, statusEnvio: 0}
	code, corpo := chamaConsultar(t, sis, http.MethodGet, "/consultar?cpf=52998224725&telefone=11987654321", "")
	if code != http.StatusFailedDependency || sis.envios != 1 {
		t.Fatalf("status = %d, envios = %d (não pode repetir sozinho), corpo = %s", code, sis.envios, corpo)
	}
	if !strings.Contains(corpo, "confira em /resultado antes de reenviar") || !strings.Contains(corpo, `"enviado":false`) {
		t.Errorf("resposta = %s", corpo)
	}
}
