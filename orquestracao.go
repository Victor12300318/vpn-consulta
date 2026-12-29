package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	neturl "net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Etapas de um acompanhamento, na ordem em que acontecem.
const (
	EtapaAguardando   = "aguardando_resultado" // cadastro enviado, esperando o sistema processar
	EtapaInjetando    = "enviando_contexto"    // resultado obtido, entregando aos destinos
	EtapaConcluido    = "contexto_enviado"     // entregue na ElevenLabs e/ou no callback
	EtapaFalhaInjecao = "falha_no_envio"       // resultado obtido, mas algum destino não recebeu
	EtapaSemResultado = "sem_resultado"        // o prazo acabou sem registro finalizado
	EtapaErro         = "erro"                 // a consulta ou o envio do cadastro falhou
)

// IDs de conversa: os da ElevenLabs ("conv_...") e os do Chatwoot (números).
var reConversationID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ResultadoCPF é o que importa de um registro de /api/results.
type ResultadoCPF struct {
	Elegivel       bool            `json:"elegivel"`
	StatusProposta string          `json:"status_proposta"`
	Score          string          `json:"score,omitempty"`
	Observacao     string          `json:"observacao,omitempty"`
	Registro       json.RawMessage `json:"registro"`
}

type Evento struct {
	Em    time.Time `json:"em"`
	Texto string    `json:"texto"`
}

// Destinos diz para onde vai o resultado. Sem callback_url, conversation_id é
// uma conversa da ElevenLabs e o resultado é injetado nela. Com callback_url
// (n8n/Chatwoot), conversation_id e account_id só são ecoados no POST do
// webhook e nada é injetado na ElevenLabs.
type Destinos struct {
	ConversationID string `json:"conversation_id,omitempty"`
	WorkspaceID    string `json:"workspace_id,omitempty"`
	AccountID      string `json:"account_id,omitempty"`
	CallbackURL    string `json:"callback_url,omitempty"`
}

func (d Destinos) algum() bool          { return d.ConversationID != "" || d.CallbackURL != "" }
func (d Destinos) paraElevenLabs() bool { return d.CallbackURL == "" && d.ConversationID != "" }

// Acompanhamento liga uma consulta de CPF aos destinos do resultado.
type Acompanhamento struct {
	ID       string `json:"id"`
	CPF      string `json:"cpf"`
	Telefone string `json:"telefone"`
	Destinos
	EntregueElevenLabs bool          `json:"entregue_elevenlabs,omitempty"`
	EntregueCallback   bool          `json:"entregue_callback,omitempty"`
	Workspace          string        `json:"workspace,omitempty"`
	Etapa              string        `json:"etapa"`
	Resultado          *ResultadoCPF `json:"resultado,omitempty"`
	Contexto           string        `json:"contexto,omitempty"`
	Erro               string        `json:"erro,omitempty"`
	CriadoEm           time.Time     `json:"criado_em"`
	AtualizadoEm       time.Time     `json:"atualizado_em"`
	Eventos            []Evento      `json:"eventos"`
}

// Injetor envia o texto como contextual_update na conversa e devolve o nome do
// workspace usado. workspaceID vazio: descobrir pelo ID da conversa.
type Injetor func(ctx context.Context, workspaceID, conversationID, texto string) (workspace string, err error)

// Orquestrador guarda os acompanhamentos em memória (os mais recentes) e roda
// cada um numa goroutine própria, independente da requisição que o criou.
type Orquestrador struct {
	mu    sync.Mutex
	itens map[string]*Acompanhamento
	ordem []string

	buscar     func(ctx context.Context, cpf string) ([]json.RawMessage, error)
	injetar    Injetor
	notificar  func(ctx context.Context, url string, corpo []byte) error
	intervalo  time.Duration
	prazo      time.Duration
	tentativas int
	limite     int
}

func novoOrquestrador(buscar func(context.Context, string) ([]json.RawMessage, error), injetar Injetor, intervalo, prazo time.Duration) *Orquestrador {
	return &Orquestrador{
		itens:      map[string]*Acompanhamento{},
		buscar:     buscar,
		injetar:    injetar,
		notificar:  postCallback,
		intervalo:  intervalo,
		prazo:      prazo,
		tentativas: 3,
		limite:     300,
	}
}

func novoID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "acp_" + hex.EncodeToString(b)
}

// criar registra um acompanhamento novo na etapa dada.
func (o *Orquestrador) criar(cpf, telefone string, d Destinos, etapa, texto string) string {
	agora := time.Now()
	a := &Acompanhamento{
		ID: novoID(), CPF: cpf, Telefone: telefone, Destinos: d,
		Etapa: etapa, CriadoEm: agora, AtualizadoEm: agora,
		Eventos: []Evento{{agora, texto}},
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.itens[a.ID] = a
	o.ordem = append(o.ordem, a.ID)
	for len(o.ordem) > o.limite {
		delete(o.itens, o.ordem[0])
		o.ordem = o.ordem[1:]
	}
	return a.ID
}

// atualizar aplica fn ao acompanhamento sob o lock e registra o evento, se houver.
func (o *Orquestrador) atualizar(id, evento string, fn func(a *Acompanhamento)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	a, ok := o.itens[id]
	if !ok {
		return
	}
	if fn != nil {
		fn(a)
	}
	a.AtualizadoEm = time.Now()
	if evento != "" {
		a.Eventos = append(a.Eventos, Evento{a.AtualizadoEm, evento})
		log.Printf("acompanhamento %s cpf=%s conv=%s: %s", a.ID, a.CPF, a.ConversationID, evento)
	}
}

func copia(a *Acompanhamento) Acompanhamento {
	c := *a
	c.Eventos = append([]Evento(nil), a.Eventos...)
	if a.Resultado != nil {
		r := *a.Resultado
		c.Resultado = &r
	}
	return c
}

func (o *Orquestrador) Obter(id string) (Acompanhamento, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	a, ok := o.itens[id]
	if !ok {
		return Acompanhamento{}, false
	}
	return copia(a), true
}

// Listar devolve os acompanhamentos do mais recente para o mais antigo.
func (o *Orquestrador) Listar() []Acompanhamento {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]Acompanhamento, 0, len(o.ordem))
	for i := len(o.ordem) - 1; i >= 0; i-- {
		out = append(out, copia(o.itens[o.ordem[i]]))
	}
	return out
}

// Acompanhar espera o resultado desta consulta e o envia à conversa.
//
// antes são os registros do CPF lidos antes do envio do cadastro. O sistema
// guarda uma linha por CPF e, num reenvio, atualiza essa linha: o resultado é
// um registro finalizado diferente de todos os de antes, ou qualquer registro
// finalizado depois de o CPF ter aparecido "processando".
func (o *Orquestrador) Acompanhar(id, cpf string, antes []json.RawMessage) {
	o.AcompanharCom(id, cpf, antes, o.buscar)
}

// AcompanharCom é Acompanhar lendo as linhas com buscar (no Conecta, só as
// do protocolo da proposta criada).
func (o *Orquestrador) AcompanharCom(id, cpf string, antes []json.RawMessage, buscar func(ctx context.Context, cpf string) ([]json.RawMessage, error)) {
	vistos := make(map[string]bool, len(antes))
	for _, r := range antes {
		vistos[impressao(r)] = true
	}
	viuProcessando := false

	ctx, cancel := context.WithTimeout(context.Background(), o.prazo)
	defer cancel()
	t := time.NewTicker(o.intervalo)
	defer t.Stop()

	ultimoErro, avisouProcessando := "", false
	for {
		select {
		case <-ctx.Done():
			o.atualizar(id, fmt.Sprintf("sem registro finalizado em %s; nada foi enviado à conversa", o.prazo), func(a *Acompanhamento) {
				a.Etapa = EtapaSemResultado
				a.Erro = "o sistema não finalizou a análise dentro do prazo"
			})
			o.AvisarErro(id) // o webhook recebe ERRO, para não deixar o cliente esperando
			return
		case <-t.C:
		}

		regs, err := buscar(ctx, cpf)
		if err != nil {
			if msg := err.Error(); msg != ultimoErro && ctx.Err() == nil {
				ultimoErro = msg
				o.atualizar(id, "falha ao ler os resultados (tentando de novo): "+msg, nil)
			}
			continue
		}
		ultimoErro = ""

		for i := len(regs) - 1; i >= 0; i-- {
			final, res := avaliaRegistro(regs[i])
			if !final {
				viuProcessando = true
				if !avisouProcessando {
					avisouProcessando = true
					o.atualizar(id, "o sistema está processando o CPF", nil)
				}
				break // o registro mais recente ainda não terminou
			}
			if vistos[impressao(regs[i])] && !viuProcessando {
				continue // ainda é o resultado de antes do envio
			}
			if strings.EqualFold(res.StatusProposta, "erro") {
				// Falha técnica do robô: não é reprovação, então não diz
				// "inelegível" a ninguém; o callback recebe ERRO.
				o.atualizar(id, "o sistema falhou ao analisar o CPF: "+res.Observacao, func(a *Acompanhamento) {
					a.Etapa = EtapaErro
					a.Erro = "falha técnica na análise: " + res.Observacao
				})
				o.AvisarErro(id)
				return
			}
			texto := textoContexto(res)
			if guardavel(res) {
				guardar("salvar o resultado", func(ctx context.Context, c Cache) error { return c.SalvarResultado(ctx, cpf, res) })
			}
			o.atualizar(id, "resultado obtido: "+rotulo(res.Elegivel), func(a *Acompanhamento) {
				a.Resultado = &res
				a.Contexto = texto
				a.Etapa = EtapaInjetando
			})
			o.EnviarContexto(id)
			return
		}
	}
}

// EnviarContexto entrega o resultado já calculado a cada destino que ainda
// não o recebeu, com algumas tentativas. Também serve para reenviar pelo painel.
func (o *Orquestrador) EnviarContexto(id string) error {
	a, ok := o.Obter(id)
	if !ok {
		return fmt.Errorf("acompanhamento não encontrado")
	}
	if a.Contexto == "" {
		return fmt.Errorf("ainda não há resultado para enviar")
	}
	o.atualizar(id, "", func(a *Acompanhamento) { a.Etapa = EtapaInjetando; a.Erro = "" })

	var erros []string
	if a.paraElevenLabs() && !a.EntregueElevenLabs {
		if ws, err := o.entregarElevenLabs(id, a); err != nil {
			erros = append(erros, "ElevenLabs: "+err.Error())
		} else {
			o.atualizar(id, "contexto enviado à conversa da ElevenLabs", func(a *Acompanhamento) { a.EntregueElevenLabs = true; a.Workspace = ws })
		}
	}
	if a.CallbackURL != "" && !a.EntregueCallback {
		if err := o.entregarCallback(id, a); err != nil {
			erros = append(erros, "callback: "+err.Error())
		} else {
			o.atualizar(id, "", func(a *Acompanhamento) { a.EntregueCallback = true })
		}
	}

	if len(erros) > 0 {
		msg := strings.Join(erros, "; ")
		o.atualizar(id, "", func(a *Acompanhamento) { a.Etapa = EtapaFalhaInjecao; a.Erro = msg })
		return fmt.Errorf("%s", msg)
	}
	o.atualizar(id, "", func(a *Acompanhamento) { a.Etapa = EtapaConcluido })
	return nil
}

// tentar roda envio até dar certo ou acabarem as tentativas, registrando cada falha.
func (o *Orquestrador) tentar(id, destino string, envio func(ctx context.Context) error) error {
	var err error
	for n := 1; n <= o.tentativas; n++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err = envio(ctx)
		cancel()
		if err == nil {
			return nil
		}
		o.atualizar(id, fmt.Sprintf("tentativa %d de envio (%s) falhou: %v", n, destino, err), nil)
		if n < o.tentativas {
			time.Sleep(o.intervalo)
		}
	}
	return err
}

func (o *Orquestrador) entregarElevenLabs(id string, a Acompanhamento) (string, error) {
	if o.injetar == nil {
		return "", fmt.Errorf("injeção não configurada")
	}
	var ws string
	err := o.tentar(id, "ElevenLabs", func(ctx context.Context) (err error) {
		ws, err = o.injetar(ctx, a.WorkspaceID, a.ConversationID, a.Contexto)
		return err
	})
	return ws, err
}

// AvisarErro manda status ERRO ao callback de um acompanhamento sem resultado
// (consulta falhou ou o prazo acabou). Sem callback_url, não faz nada.
func (o *Orquestrador) AvisarErro(id string) {
	a, ok := o.Obter(id)
	if !ok || a.CallbackURL == "" || a.EntregueCallback {
		return
	}
	if err := o.entregarCallback(id, a); err == nil {
		o.atualizar(id, "", func(a *Acompanhamento) { a.EntregueCallback = true })
	}
}

func (o *Orquestrador) entregarCallback(id string, a Acompanhamento) error {
	corpo, _ := json.Marshal(payloadCallback(a))
	err := o.tentar(id, "callback", func(ctx context.Context) error { return o.notificar(ctx, a.CallbackURL, corpo) })
	if err == nil {
		o.atualizar(id, "resultado enviado ao callback", nil)
	}
	return err
}

// PayloadCallback é o corpo do POST em callback_url.
type PayloadCallback struct {
	ConversationID   string `json:"conversation_id"` // ecoado da chamada ao /consultar
	AccountID        string `json:"account_id"`      // ecoado da chamada ao /consultar
	Status           string `json:"status"`          // "ELEGIVEL", "INELEGIVEL" ou "ERRO"
	Score            string `json:"score"`           // "" quando não há score
	Motivo           string `json:"motivo"`          // observação do sistema, ou o erro quando ERRO
	Mensagem         string `json:"mensagem"`        // texto pronto para o contexto do agente
	CPF              string `json:"cpf"`
	AcompanhamentoID string `json:"acompanhamento_id"`
}

func payloadCallback(a Acompanhamento) PayloadCallback {
	p := PayloadCallback{
		ConversationID: a.ConversationID, AccountID: a.AccountID,
		Status: "ERRO", Motivo: a.Erro,
		Mensagem: "Não foi possível obter o resultado da consulta de CPF do cliente.",
		CPF:      a.CPF, AcompanhamentoID: a.ID,
	}
	if r := a.Resultado; r != nil {
		p.Status = statusDe(r.Elegivel)
		p.Score, p.Motivo, p.Mensagem = r.Score, r.Observacao, a.Contexto
	}
	return p
}

// Cliente do callback: sai direto, sem o proxy da VPN.
var clienteCallback = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil}}

// CALLBACK_TOKEN, se definido, vai no header X-Callback-Token para o webhook conferir.
var tokenCallback = os.Getenv("CALLBACK_TOKEN")

func postCallback(ctx context.Context, url string, corpo []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(corpo))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tokenCallback != "" {
		req.Header.Set("X-Callback-Token", tokenCallback)
	}
	resp, err := clienteCallback.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("o webhook respondeu %d", resp.StatusCode)
	}
	return nil
}

// validaCallback aceita só https (ou http em localhost, para testes) e, se
// CALLBACK_HOSTS estiver definido, só os hosts listados ali.
func validaCallback(bruto string) error {
	u, err := neturl.Parse(bruto)
	if err != nil || u.Host == "" {
		return fmt.Errorf("callback_url inválida")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return fmt.Errorf("callback_url precisa ser https")
	}
	if permitidos := strings.TrimSpace(os.Getenv("CALLBACK_HOSTS")); permitidos != "" {
		for _, h := range strings.Split(permitidos, ",") {
			if strings.EqualFold(strings.TrimSpace(h), u.Hostname()) {
				return nil
			}
		}
		return fmt.Errorf("host da callback_url não está em CALLBACK_HOSTS")
	}
	return nil
}

// impressao identifica o conteúdo de um registro sem "TEMPO EM PROCESSAMENTO",
// que o sistema recalcula a cada leitura enquanto o CPF está processando.
func impressao(raw json.RawMessage) string {
	var campos map[string]any
	if json.Unmarshal(raw, &campos) != nil {
		return string(raw)
	}
	delete(campos, "TEMPO EM PROCESSAMENTO")
	b, _ := json.Marshal(campos) // chaves em ordem: mesma impressão para o mesmo conteúdo
	return string(b)
}

// guardavel diz se o resultado pode ser reaproveitado: só "sucesso" e
// "insucesso" com motivo de negócio. Falhas técnicas do robô (campo
// obrigatório, CPF inválido no sistema) e status N/A são consultados de novo.
func guardavel(r ResultadoCPF) bool {
	switch strings.ToLower(r.StatusProposta) {
	case "sucesso":
		return true
	case "insucesso":
		o := strings.ToLower(r.Observacao)
		return !strings.Contains(o, "campo obrigatório") && !strings.Contains(o, "cpf/cnpj inválido")
	}
	return false
}

// statusDe é o status sem acento usado nas respostas JSON e no callback.
func statusDe(elegivel bool) string {
	if elegivel {
		return "ELEGIVEL"
	}
	return "INELEGIVEL"
}

func rotulo(elegivel bool) string {
	if elegivel {
		return "ELEGÍVEL"
	}
	return "INELEGÍVEL"
}

// avaliaRegistro diz se o registro já foi finalizado pelo robô e, se sim, se o
// cliente é elegível. Regra: STATUS DA PROPOSTA "sucesso" é elegível; qualquer
// outro valor ("insucesso", "N/A") é inelegível.
func avaliaRegistro(raw json.RawMessage) (bool, ResultadoCPF) {
	var campos map[string]any
	if json.Unmarshal(raw, &campos) != nil {
		return false, ResultadoCPF{}
	}
	texto := func(v any) string {
		s := strings.TrimSpace(fmt.Sprint(v))
		if v == nil || strings.EqualFold(s, "N/A") {
			return ""
		}
		return s
	}
	if !strings.EqualFold(texto(campos["STATUS RPA"]), "finalizado") {
		return false, ResultadoCPF{}
	}
	res := ResultadoCPF{
		StatusProposta: texto(campos["STATUS DA PROPOSTA"]),
		Registro:       raw,
	}
	res.Elegivel = strings.EqualFold(res.StatusProposta, "sucesso")
	switch s := campos["SCORE LIBERADO"].(type) {
	case float64:
		if s == math.Trunc(s) {
			res.Score = fmt.Sprintf("%.0f", s)
		} else {
			res.Score = fmt.Sprintf("%g", s)
		}
	default:
		res.Score = texto(s)
	}
	for k, v := range campos { // "OBSERVAÇÕES DO SISTEMA", sem depender da acentuação
		if strings.HasPrefix(strings.ToUpper(k), "OBSERVA") {
			res.Observacao = texto(v)
		}
	}
	return true, res
}

// textoContexto é o que a ElevenLabs recebe como contextual_update.
func textoContexto(r ResultadoCPF) string {
	var b strings.Builder
	b.WriteString("Resultado da consulta de CPF do cliente: ")
	b.WriteString(rotulo(r.Elegivel))
	b.WriteString(".")
	if r.Elegivel && r.Score != "" {
		b.WriteString(" Score liberado: " + r.Score + ".")
	}
	if !r.Elegivel && r.Observacao != "" {
		b.WriteString(" Motivo informado pelo sistema: " + strings.TrimRight(r.Observacao, ". ") + ".")
	}
	return b.String()
}
