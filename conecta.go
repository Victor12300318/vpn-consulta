package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Conecta é o portal ConectATN (https://conecta.atnctc.com.br), que substitui o
// sistema antigo quando CONECTA_LOGIN e CONECTA_SENHA estão definidos:
//
//	GET  /api/checkbem?cpf=...                 dados do CPF
//	POST /api/portabilidade {numero, cpf}      operadora e titularidade da linha
//	POST /api/conectatn/v1/propostas           pede o score (cria a proposta)
//	GET  /api/conectatn/v1/acompanhamento      uma linha por proposta, com o score
//
// O login (POST /api/login-local {login, senha}) devolve o cookie de sessão
// conectatn_teste_usuario, que vence em cerca de 8 horas: o cliente entra de
// novo sozinho quando o portal responde 401 ou 403.
type Conecta struct {
	base, login, senha string
	http               *http.Client
	mu                 sync.Mutex // um login por vez
	logado             bool
}

// conecta é nil sem CONECTA_LOGIN: aí vale o sistema antigo (UPSTREAM_URL).
var conecta = novoConecta(getenv("CONECTA_URL", "https://conecta.atnctc.com.br"), getenv("CONECTA_LOGIN", ""), getenv("CONECTA_SENHA", ""))

func novoConecta(base, login, senha string) *Conecta {
	if login == "" || senha == "" {
		return nil
	}
	jar, _ := cookiejar.New(nil)
	return &Conecta{
		base: strings.TrimRight(base, "/"), login: login, senha: senha,
		// Portal na internet: sai direto, sem o proxy da VPN.
		http: &http.Client{
			Timeout: 20 * time.Second, Jar: jar, Transport: &http.Transport{Proxy: nil},
			// Um redirecionamento (para /login) é sessão vencida, não resposta.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

var errSessao = errors.New("sessão do portal recusada")

func (c *Conecta) entrar(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	corpo, _ := json.Marshal(map[string]string{"login": c.login, "senha": c.senha})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/login-local", bytes.NewReader(corpo))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("login no portal: %w", err)
	}
	defer resp.Body.Close()
	var r struct {
		Erro        string `json:"erro"`
		TrocarSenha bool   `json:"trocarSenha"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&r)
	switch {
	case resp.StatusCode != http.StatusOK:
		if r.Erro == "" {
			r.Erro = fmt.Sprintf("o portal respondeu %d", resp.StatusCode)
		}
		return fmt.Errorf("login no portal recusado: %s", r.Erro)
	case r.TrocarSenha:
		return errors.New("o portal pede a troca da senha deste usuário: troque no navegador e atualize CONECTA_SENHA")
	}
	c.logado = true
	log.Print("conecta: sessão aberta no portal")
	return nil
}

// chamar faz a requisição com a sessão, entrando de novo uma vez se ela venceu.
// Devolve status e corpo (até 4 MB).
func (c *Conecta) chamar(ctx context.Context, metodo, caminho string, corpo any) (int, []byte, error) {
	for tentativa := 0; tentativa < 2; tentativa++ {
		c.mu.Lock()
		logado := c.logado
		c.mu.Unlock()
		if !logado {
			if err := c.entrar(ctx); err != nil {
				return 0, nil, err
			}
		}
		var leitor io.Reader
		if corpo != nil {
			b, _ := json.Marshal(corpo)
			leitor = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, metodo, c.base+caminho, leitor)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Accept", "application/json")
		if corpo != nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", c.base)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return 0, nil, err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if err != nil {
			return 0, nil, err
		}
		// Hoje o portal responde 401 em JSON; 403 e 3xx também contam como sessão vencida.
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
			(resp.StatusCode >= 300 && resp.StatusCode < 400) {
			c.mu.Lock()
			c.logado = false
			c.mu.Unlock()
			continue
		}
		return resp.StatusCode, b, nil
	}
	return 0, nil, errSessao
}

// pessoaConecta é o que /api/checkbem devolve.
type pessoaConecta struct {
	CPF            string `json:"cpf"`
	Nome           string `json:"nome"`
	Sexo           string `json:"sexo"`
	DataNascimento string `json:"dataNascimento"` // AAAA-MM-DD
	NomeMae        string `json:"nomeMae"`
}

// ConsultarCPF devolve os dados no formato que o resto do serviço já usa
// (nome, data_nascimento DD/MM/AAAA, nome_mae), mais sexo e a pessoa original.
func (c *Conecta) ConsultarCPF(ctx context.Context, cpf string) (int, []byte, error) {
	status, corpo, err := c.chamar(ctx, http.MethodGet, "/api/checkbem?"+url.Values{"cpf": {cpf}}.Encode(), nil)
	if err != nil || status != http.StatusOK {
		return status, corpo, err
	}
	var r struct {
		OK     bool          `json:"ok"`
		Pessoa pessoaConecta `json:"pessoa"`
	}
	if json.Unmarshal(corpo, &r) != nil || !r.OK {
		return http.StatusUnprocessableEntity, corpo, nil
	}
	return status, jsonSemEscape(map[string]any{
		"nome":            r.Pessoa.Nome,
		"data_nascimento": dataBR(r.Pessoa.DataNascimento),
		"nome_mae":        r.Pessoa.NomeMae,
		"sexo":            r.Pessoa.Sexo,
		"pessoa":          r.Pessoa,
	}), nil
}

// LinhaCliente é o que /api/portabilidade diz da linha do cliente.
type LinhaCliente struct {
	Operadora string `json:"operadora"`
	Titular   bool   `json:"titular"`      // a titularidade "confere" com o CPF
	Situacao  string `json:"titularidade"` // como o portal escreveu (ex.: "confere")
	Ativa     bool   `json:"ativa"`
	Plano     string `json:"plano"`
	JaPortado bool   `json:"ja_portado"`
	Portada   string `json:"data_portabilidade,omitempty"`
	Erro      string `json:"erro,omitempty"`
}

// Linha consulta a operadora e a titularidade do número para o CPF. Uma
// falha volta em Erro: ela não impede a consulta do CPF.
func (c *Conecta) Linha(ctx context.Context, numero, cpf string) LinhaCliente {
	status, corpo, err := c.chamar(ctx, http.MethodPost, "/api/portabilidade", map[string]string{"numero": numero, "cpf": cpf})
	if err != nil {
		return LinhaCliente{Erro: "falha ao consultar a operadora: " + err.Error()}
	}
	var r struct {
		OK           bool `json:"ok"`
		Titularidade struct {
			Situacao string `json:"situacao"`
			Ativa    bool   `json:"ativa"`
			Plano    string `json:"plano"`
		} `json:"titularidade"`
		Linha struct {
			Operadora         string `json:"operadora"`
			JaPortado         bool   `json:"jaPortado"`
			DataPortabilidade string `json:"dataPortabilidade"`
		} `json:"linha"`
		Erro string `json:"erro"`
	}
	json.Unmarshal(corpo, &r)
	l := LinhaCliente{
		Operadora: r.Linha.Operadora, Situacao: r.Titularidade.Situacao,
		Titular: strings.EqualFold(r.Titularidade.Situacao, "confere"),
		Ativa:   r.Titularidade.Ativa, Plano: r.Titularidade.Plano,
		JaPortado: r.Linha.JaPortado, Portada: r.Linha.DataPortabilidade,
	}
	if status != http.StatusOK || !r.OK || l.Operadora == "" {
		l.Erro = r.Erro
		if l.Erro == "" {
			l.Erro = fmt.Sprintf("o portal não identificou a operadora da linha (status %d)", status)
		}
	}
	return l
}

// PedirScore cria a proposta de score. consulta é o corpo devolvido por
// ConsultarCPF e operadora a de Linha. Devolve o status da criação, a
// resposta do portal e o protocolo para acompanhar.
func (c *Conecta) PedirScore(ctx context.Context, cpf, telefone string, consulta []byte, operadora string) (int, []byte, string, error) {
	var dados struct {
		Pessoa pessoaConecta `json:"pessoa"`
	}
	json.Unmarshal(consulta, &dados)

	// Proposta só de score, como o portal envia pela tela de atendimento.
	proposta := map[string]any{
		"origem_envio": "PORTAL", "tipo_fluxo": "SCORE", "conexao_fast": false, "peso_prioridade": 0,
		"cpf_cnpj": cpfFormatado(cpf), "nome_cliente": dados.Pessoa.Nome, "data_nascimento": dados.Pessoa.DataNascimento,
		"nome_mae": dados.Pessoa.NomeMae, "sexo": dados.Pessoa.Sexo,
		"telefone_1": nil, "telefone_2": nil, "email": nil, "cep": nil, "logradouro": nil, "numero_endereco": nil,
		"complemento": nil, "bairro": nil, "cidade": nil, "uf_endereco": nil, "referencia_endereco": nil,
		"produto": nil, "regra_id": nil, "tipo_fatura": "BOLETO",
		"data_venda":        time.Now().In(fusoBrasilia).Format(time.DateOnly),
		"tem_portabilidade": true, "numero_portabilidade": telefoneFormatado(telefone),
		"operadora_atual_informada": operadora, "portabilidade_antecipada": true,
		"sms_previo": false, "possui_esim": false, "possui_numero_provisorio": false, "possui_nack": false,
	}
	status, corpo, err := c.chamar(ctx, http.MethodPost, "/api/conectatn/v1/propostas", proposta)
	if err != nil {
		return 0, nil, "", fmt.Errorf("criação da proposta: %w", err)
	}
	var prop struct {
		Protocolo string `json:"protocolo_interno"`
	}
	json.Unmarshal(corpo, &prop)
	return status, corpo, prop.Protocolo, nil
}

// BuscarPropostas lista as propostas dos últimos 31 dias que batem com busca
// (CPF ou protocolo), já no formato das linhas de /api/results do sistema
// antigo, para o acompanhamento, o /resultado e o n8n seguirem iguais. A linha
// original do portal vai em "conecta". Com protocolo, fica só a proposta dele
// (a busca do portal é por texto e pode trazer outras).
func (c *Conecta) BuscarPropostas(ctx context.Context, busca, protocolo string) ([]json.RawMessage, error) {
	hoje := time.Now().In(fusoBrasilia)
	q := url.Values{
		"limite": {"50"}, "offset": {"0"}, "busca": {busca},
		"data_inicio": {hoje.AddDate(0, 0, -31).Format(time.DateOnly)}, "data_fim": {hoje.Format(time.DateOnly)},
	}
	status, corpo, err := c.chamar(ctx, http.MethodGet, "/api/conectatn/v1/acompanhamento?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("falha ao consultar o portal: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("o portal respondeu %d ao listar as propostas", status)
	}
	var r struct {
		Itens []json.RawMessage `json:"itens"`
	}
	if err := json.Unmarshal(corpo, &r); err != nil {
		return nil, fmt.Errorf("resposta inesperada do portal: esperava {\"itens\": [...]}")
	}
	out := make([]json.RawMessage, 0, len(r.Itens))
	for _, item := range r.Itens {
		var id struct {
			Protocolo string `json:"protocolo_interno"`
		}
		json.Unmarshal(item, &id)
		if protocolo != "" && id.Protocolo != protocolo {
			continue
		}
		out = append(out, linhaLegada(item))
	}
	return out, nil
}

// linhaLegada traduz uma proposta do portal para as chaves do sistema antigo.
func linhaLegada(item json.RawMessage) json.RawMessage {
	var p struct {
		CPF          string   `json:"cpf_cnpj"`
		Protocolo    string   `json:"protocolo_interno"`
		QuemEnviou   string   `json:"usuario_origem_nome"`
		Status       string   `json:"status"`
		Etapa        string   `json:"etapa_atual"`
		StatusScore  string   `json:"status_score"`
		Score        *float64 `json:"score"`
		MsgScore     string   `json:"mensagem_score"`
		MsgPublica   string   `json:"mensagem_publica"`
		TipoFalha    *string  `json:"tipo_falha"`
		Numero       string   `json:"numero_portabilidade"`
		AtualizadoEm string   `json:"atualizado_em"`
	}
	json.Unmarshal(item, &p)
	up := strings.ToUpper
	final := up(p.Etapa) == "SCORE_FINALIZADO" || strings.HasPrefix(up(p.Etapa), "ERRO") ||
		up(p.Status) == "SUCESSO" || up(p.Status) == "INSUCESSO"

	// Só APROVADO vira elegível: um elegível errado ficaria guardado para
	// sempre. Qualquer valor que ainda não vimos sai como erro, sem resultado.
	proposta := "N/A"
	switch up(p.StatusScore) {
	case "APROVADO":
		proposta = "sucesso"
	case "REPROVADO":
		proposta = "insucesso"
	case "ERRO":
		proposta = "erro"
	case "":
		if final {
			proposta = "erro"
			log.Printf("conecta: proposta %s finalizada sem status_score (status %q, etapa %q)", p.Protocolo, p.Status, p.Etapa)
		}
	default:
		proposta = "erro"
		log.Printf("conecta: proposta %s com status_score desconhecido %q", p.Protocolo, p.StatusScore)
		if !final {
			proposta = "N/A"
		}
	}
	rpa := "processando"
	if final {
		rpa = "finalizado"
	}
	var score any = "N/A"
	if p.Score != nil {
		score = *p.Score
	}
	obs := p.MsgScore
	if obs == "" {
		obs = p.MsgPublica
	}
	if obs == "" || proposta == "sucesso" {
		obs = "N/A"
	}
	return jsonSemEscape(map[string]any{
		"CPF ENVIADO":            somenteDigitos(p.CPF),
		"PROTOCOLO":              p.Protocolo,
		"QUEM ENVIOU":            p.QuemEnviou,
		"SCORE LIBERADO":         score,
		"STATUS DA PROPOSTA":     proposta,
		"STATUS RPA":             rpa,
		"OBSERVAÇÕES DO SISTEMA": obs,
		"TELEFONE":               somenteDigitos(p.Numero),
		"DATA_ULTIMA_ATT":        p.AtualizadoEm,
		"conecta":                item,
	})
}

var fusoBrasilia = time.FixedZone("BRT", -3*3600) // sem horário de verão desde 2019

func dataBR(iso string) string {
	if t, err := time.Parse(time.DateOnly, iso); err == nil {
		return t.Format("02/01/2006")
	}
	return iso
}

func cpfFormatado(c string) string {
	if len(c) != 11 {
		return c
	}
	return c[:3] + "." + c[3:6] + "." + c[6:9] + "-" + c[9:]
}

func telefoneFormatado(t string) string {
	if len(t) != 11 {
		return t
	}
	return "(" + t[:2] + ") " + t[2:7] + "-" + t[7:]
}

func jsonSemEscape(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return bytes.TrimSpace(b.Bytes())
}
