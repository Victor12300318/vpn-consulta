package main

import (
	"encoding/json"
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
