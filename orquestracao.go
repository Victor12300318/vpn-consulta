package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Etapas de um acompanhamento, na ordem em que acontecem.
const (
	EtapaAguardando   = "aguardando_resultado" // cadastro enviado, esperando o sistema processar
	EtapaInjetando    = "enviando_contexto"    // resultado obtido, enviando à ElevenLabs
	EtapaConcluido    = "contexto_enviado"     // contexto entregue na conversa
	EtapaFalhaInjecao = "falha_no_envio"       // resultado obtido, mas a ElevenLabs não recebeu
	EtapaSemResultado = "sem_resultado"        // o prazo acabou sem registro finalizado
	EtapaErro         = "erro"                 // a consulta ou o envio do cadastro falhou
)

var reConversationID = regexp.MustCompile(`^[A-Za-z0-9_-]{6,128}$`)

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

// Acompanhamento liga uma consulta de CPF a uma conversa da ElevenLabs.
type Acompanhamento struct {
	ID             string        `json:"id"`
	CPF            string        `json:"cpf"`
	Telefone       string        `json:"telefone"`
	ConversationID string        `json:"conversation_id"`
	WorkspaceID    string        `json:"workspace_id,omitempty"`
	Workspace      string        `json:"workspace,omitempty"`
	Etapa          string        `json:"etapa"`
	Resultado      *ResultadoCPF `json:"resultado,omitempty"`
	Contexto       string        `json:"contexto,omitempty"`
	Erro           string        `json:"erro,omitempty"`
	CriadoEm       time.Time     `json:"criado_em"`
	AtualizadoEm   time.Time     `json:"atualizado_em"`
	Eventos        []Evento      `json:"eventos"`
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
func (o *Orquestrador) criar(cpf, telefone, convID, wsID, etapa, texto string) string {
	agora := time.Now()
	a := &Acompanhamento{
		ID: novoID(), CPF: cpf, Telefone: telefone, ConversationID: convID, WorkspaceID: wsID,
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
			return
		case <-t.C:
		}

		regs, err := o.buscar(ctx, cpf)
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
			texto := textoContexto(res)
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

// EnviarContexto injeta o contexto já calculado na conversa, com algumas
// tentativas. Também serve para reenviar pelo painel.
func (o *Orquestrador) EnviarContexto(id string) error {
	a, ok := o.Obter(id)
	if !ok {
		return fmt.Errorf("acompanhamento não encontrado")
	}
	if a.Contexto == "" {
		return fmt.Errorf("ainda não há resultado para enviar")
	}
	if o.injetar == nil {
		o.atualizar(id, "injeção não configurada", func(a *Acompanhamento) { a.Etapa = EtapaFalhaInjecao; a.Erro = "injeção não configurada" })
		return fmt.Errorf("injeção não configurada")
	}
	o.atualizar(id, "", func(a *Acompanhamento) { a.Etapa = EtapaInjetando; a.Erro = "" })

	var err error
	for n := 1; n <= o.tentativas; n++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		var ws string
		ws, err = o.injetar(ctx, a.WorkspaceID, a.ConversationID, a.Contexto)
		cancel()
		if err == nil {
			o.atualizar(id, "contexto enviado à conversa", func(a *Acompanhamento) {
				a.Etapa = EtapaConcluido
				a.Workspace = ws
				a.Erro = ""
			})
			return nil
		}
		o.atualizar(id, fmt.Sprintf("tentativa %d de envio falhou: %v", n, err), nil)
		if n < o.tentativas {
			time.Sleep(o.intervalo)
		}
	}
	o.atualizar(id, "", func(a *Acompanhamento) { a.Etapa = EtapaFalhaInjecao; a.Erro = err.Error() })
	return err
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
