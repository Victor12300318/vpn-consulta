package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

var (
	// Endereço em que este serviço escuta (env PORT, ex.: ":8080").
	listenAddr = getenv("PORT", ":8080")
	// Base do serviço consultado (env UPSTREAM_URL).
	upstreamURL = getenv("UPSTREAM_URL", "http://192.168.101.37:8001")
	// Chave opcional (env API_KEY): se definida, é exigida no header X-API-Key.
	apiKey = os.Getenv("API_KEY")
	// Quem aparece como responsável pelo envio no sistema (env COLABORADOR e SUPERVISAO).
	colaborador = getenv("COLABORADOR", "Mariana")
	supervisao  = getenv("SUPERVISAO", "Idalina")

	client = &http.Client{Timeout: 15 * time.Second}

	// Acompanhamentos das consultas que trazem o ID da conversa da ElevenLabs.
	// RESULTADO_INTERVALO: de quanto em quanto tempo /api/results é lido.
	// RESULTADO_PRAZO: quanto tempo esperar o registro ser finalizado.
	orq = novoOrquestrador(
		func(ctx context.Context, cpf string) ([]json.RawMessage, error) {
			regs, _, err := buscaRegistros(ctx, cpf)
			return regs, err
		},
		nil, // o injetor da ElevenLabs é ligado em montaRotas
		intervaloEnv("RESULTADO_INTERVALO", 5*time.Second),
		intervaloEnv("RESULTADO_PRAZO", 20*time.Minute),
	)
)

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	if !strings.Contains(listenAddr, ":") {
		listenAddr = ":" + listenAddr
	}

	if apiKey == "" {
		log.Print("aviso: API_KEY não definida, o endpoint está aberto a qualquer chamador")
	}

	if dsn := os.Getenv("DATABASE_URL"); dsn != "" || os.Getenv("PGHOST") != "" {
		conectaCacheAoFundo(dsn)
	} else {
		log.Print("aviso: sem DATABASE_URL nem PGHOST, consultas não são guardadas nem reaproveitadas")
	}

	mux := montaRotas()

	log.Printf("escutando em %s -> %s", listenAddr, upstreamURL)
	log.Fatal(http.ListenAndServe(listenAddr, mux))
}

// consultarHandler consulta o CPF em /api/checkbem e, com os dados retornados,
// envia o cadastro para /api/submit.
//
//	GET  /consultar?cpf=52998224725&telefone=11987654321
//	POST /consultar   {"cpf": "529.982.247-25", "telefone": "(11) 98765-4321"}
//
// Opcional, para receber o resultado (ver orquestracao.go):
//   - conversation_id (e workspace_id) da ElevenLabs: o resultado é injetado
//     na conversa como contextual_update;
//   - callback_url (com conversation_id e account_id do Chatwoot, por exemplo):
//     o resultado vai por POST JSON para essa URL, ecoando os dois IDs; nada é
//     injetado na ElevenLabs.
//
// A resposta não espera o resultado: traz o id do acompanhamento, visível no painel.
//
// CPF e telefone são validados antes de qualquer chamada ao sistema. O envio só
// acontece se a consulta responder 200 com nome, data de nascimento e nome da mãe.
// Cada chamada bem-sucedida cria um registro: não há repetição automática.
//
// Se API_KEY estiver definida, toda requisição precisa do header X-API-Key.
// A saída para o upstream respeita HTTP_PROXY/HTTPS_PROXY (ex.: socks5://consulta-vpn:1080),
// que é como o serviço alcança a rede da VPN quando roda na VPS.
func consultarHandler(w http.ResponseWriter, r *http.Request) {
	if !autorizado(w, r) {
		return
	}

	var cpf, telefone string
	var d Destinos
	var forcar bool // ignora o resultado guardado e consulta o sistema de novo

	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		cpf, telefone = q.Get("cpf"), q.Get("telefone")
		d = Destinos{q.Get("conversation_id"), q.Get("workspace_id"), q.Get("account_id"), q.Get("callback_url")}
		forcar, _ = strconv.ParseBool(q.Get("forcar"))
	case http.MethodPost:
		var body struct {
			CPF      string `json:"cpf"`
			Telefone string `json:"telefone"`
			Destinos
			Forcar bool `json:"forcar"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "corpo JSON inválido, esperado {\"cpf\": \"...\", \"telefone\": \"...\"}")
			return
		}
		cpf, telefone = body.CPF, body.Telefone
		d, forcar = body.Destinos, body.Forcar
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "use GET ou POST")
		return
	}

	cpf = somenteDigitos(cpf)
	if len(cpf) != 11 {
		writeError(w, http.StatusBadRequest, "cpf deve ter 11 dígitos")
		return
	}
	if !cpfValido(cpf) {
		writeError(w, http.StatusBadRequest, "cpf inválido")
		return
	}
	telefone, ok := normalizaTelefone(telefone)
	if !ok {
		writeError(w, http.StatusBadRequest, "telefone inválido: informe um celular com DDD, 11 dígitos (ex.: 11987654321)")
		return
	}
	d.ConversationID, d.WorkspaceID = strings.TrimSpace(d.ConversationID), strings.TrimSpace(d.WorkspaceID)
	d.AccountID, d.CallbackURL = strings.TrimSpace(d.AccountID), strings.TrimSpace(d.CallbackURL)
	for nome, v := range map[string]string{"conversation_id": d.ConversationID, "workspace_id": d.WorkspaceID, "account_id": d.AccountID} {
		if v != "" && !reConversationID.MatchString(v) {
			writeError(w, http.StatusBadRequest, nome+" inválido")
			return
		}
	}
	if d.CallbackURL != "" {
		if err := validaCallback(d.CallbackURL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	// Cada chamada fica anotada no banco (consultas_cpf_log), sem atrasar a resposta.
	origem, desfecho := "sistema", "falha_na_consulta"
	defer func() {
		o, f := origem, desfecho
		go guardar("registrar a consulta", func(ctx context.Context, c Cache) error {
			return c.Registrar(ctx, cpf, telefone, d.ConversationID, o, f)
		})
	}()

	// 0) Resultado já guardado e ainda válido: responde sem consultar nem
	// reenviar ao sistema, e entrega aos destinos como se tivesse acabado de sair.
	if c := cacheAtual(); c != nil && !forcar {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		g, ok, err := c.BuscarResultado(ctx, cpf, limiteCache())
		cancel()
		if err != nil {
			log.Printf("cpf=%s cache indisponível, seguindo para o sistema: %v", cpf, err)
		} else if ok {
			res, em := g.Resultado, g.Em
			origem, desfecho = "cache", statusDe(res.Elegivel)
			// Mesmo formato da consulta normal: o agente lê os dados cadastrais
			// de "consulta" e vê "enviado": true.
			saida := map[string]any{
				"cpf": cpf, "telefone": telefone, "enviado": true, "origem": "cache",
				"consulta": map[string]any{"status": http.StatusOK, "resposta": corpoComoJSON(g.Consulta)},
				"resultado": map[string]any{
					"status": statusDe(res.Elegivel), "elegivel": res.Elegivel, "score": res.Score,
					"motivo": res.Observacao, "mensagem": textoContexto(res), "obtido_em": em,
				},
			}
			if l := consultaLinha(r.Context(), cpf, telefone); l != nil {
				saida["linha"] = l
				saida["consulta"] = map[string]any{"status": http.StatusOK, "resposta": corpoComoJSON(comLinha(g.Consulta, *l))}
			}
			if d.algum() {
				id := orq.criar(cpf, telefone, d, EtapaInjetando, "resultado reaproveitado do banco, obtido em "+em.Local().Format("02/01/2006 15:04"))
				texto := textoContexto(res)
				orq.atualizar(id, "", func(a *Acompanhamento) { a.Resultado = &res; a.Contexto = texto })
				go func() {
					// O callback não pode chegar antes de o agente terminar a resposta
					// da tool (ex.: encerrar o atendimento antes do "Encontrei no nome de...").
					if d.CallbackURL != "" && atrasoCallbackCache > 0 {
						orq.atualizar(id, fmt.Sprintf("aguardando %s antes de enviar o callback", atrasoCallbackCache), nil)
						time.Sleep(atrasoCallbackCache)
					}
					orq.EnviarContexto(id)
				}()
				saida["acompanhamento"] = map[string]any{"id": id, "conversation_id": d.ConversationID, "etapa": EtapaInjetando, "callback": d.CallbackURL != ""}
			}
			log.Printf("cpf=%s resultado do cache (%s, obtido em %s)", cpf, statusDe(res.Elegivel), em.Format(time.RFC3339))
			writeJSON(w, http.StatusOK, saida)
			return
		}
	}

	// 1) Consulta os dados do CPF. O portal Conecta vem primeiro; o sistema
	// antigo (UPSTREAM_URL) é a reserva quando o portal falha (fora do ar,
	// login recusado, erro 5xx).
	via := "sistema_antigo"
	var (
		statusConsulta int
		corpoConsulta  []byte
		err            error
	)
	if conecta != nil {
		statusConsulta, corpoConsulta, err = conecta.ConsultarCPF(r.Context(), cpf)
		if err != nil || statusConsulta == 0 || statusConsulta >= 500 {
			log.Printf("cpf=%s Conecta falhou na consulta (status %d, %v); usando o sistema antigo", cpf, statusConsulta, err)
		} else {
			via = "conecta"
		}
	}
	if via == "sistema_antigo" {
		statusConsulta, corpoConsulta, err = consultaAntiga(r.Context(), cpf)
	}
	if err != nil {
		log.Printf("cpf=%s erro na consulta: %v", cpf, err)
		msg := "falha ao consultar o serviço (nada foi enviado): " + err.Error()
		if d.algum() {
			id := orq.criar(cpf, telefone, d, EtapaErro, msg)
			orq.atualizar(id, "", func(a *Acompanhamento) { a.Erro = msg })
			go orq.AvisarErro(id)
		}
		writeError(w, http.StatusBadGateway, msg)
		return
	}

	// Operadora e titularidade da linha, junto com os dados do CPF (só com o
	// portal de pé: fora do ar, não vale esperar outra vez pelo tempo limite).
	var linha *LinhaCliente
	if via == "conecta" {
		linha = consultaLinha(r.Context(), cpf, telefone)
	}
	if linha != nil {
		corpoConsulta = comLinha(corpoConsulta, *linha)
	}

	saida := map[string]any{
		"cpf":      cpf,
		"telefone": telefone,
		"enviado":  false,
		"origem":   "sistema",
		"via":      via,
		"consulta": map[string]any{"status": statusConsulta, "resposta": corpoComoJSON(corpoConsulta)},
	}
	if linha != nil {
		saida["linha"] = linha
	}

	// Com destino para o resultado, cada desfecho vira um acompanhamento visível
	// no painel; um erro já sai como status ERRO no callback, se houver.
	// Com o cache ativo o resultado é acompanhado mesmo sem destino, só para guardá-lo.
	rastrear := d.algum() || cacheAtual() != nil
	acompanhamento := func(etapa, texto string) string {
		if !rastrear {
			return ""
		}
		id := orq.criar(cpf, telefone, d, etapa, texto)
		if etapa == EtapaErro {
			orq.atualizar(id, "", func(a *Acompanhamento) { a.Erro = texto })
			go orq.AvisarErro(id)
		}
		saida["acompanhamento"] = map[string]any{"id": id, "conversation_id": d.ConversationID, "etapa": etapa, "callback": d.CallbackURL != ""}
		return id
	}

	var dados struct {
		Nome    string `json:"nome"`
		Nasc    string `json:"data_nascimento"`
		NomeMae string `json:"nome_mae"`
	}
	ilegivel := json.Unmarshal(corpoConsulta, &dados) != nil
	nome, nasc, mae := strings.TrimSpace(dados.Nome), strings.TrimSpace(dados.Nasc), strings.TrimSpace(dados.NomeMae)
	if statusConsulta != http.StatusOK || ilegivel || nome == "" || nasc == "" || mae == "" {
		log.Printf("cpf=%s consulta status=%d sem dados completos, nada enviado", cpf, statusConsulta)
		saida["erro"] = "a consulta não retornou nome, data de nascimento e nome da mãe; nada foi enviado"
		desfecho = "consulta_incompleta"
		acompanhamento(EtapaErro, saida["erro"].(string))
		writeJSON(w, http.StatusUnprocessableEntity, saida)
		return
	}

	desfecho = "falha_no_envio"
	go guardar("salvar a consulta", func(ctx context.Context, c Cache) error {
		return c.SalvarConsulta(ctx, cpf, telefone, nome, nasc, mae, corpoConsulta)
	})

	// 2) Pede o score. No Conecta, cria a proposta; sem operadora, ou se o
	// portal falhar, o cadastro vai para o sistema antigo.
	var (
		statusEnvio int
		respEnvio   []byte
		protocolo   string
	)
	if via == "conecta" {
		if linha == nil || linha.Operadora == "" {
			log.Printf("cpf=%s Conecta sem a operadora da linha; pedindo o score pelo sistema antigo", cpf)
			via = "sistema_antigo"
		} else {
			statusEnvio, respEnvio, protocolo, err = conecta.PedirScore(r.Context(), cpf, telefone, corpoConsulta, linha.Operadora)
			if err != nil || statusEnvio < 200 || statusEnvio > 299 || protocolo == "" {
				// Uma falha sem resposta pode ter criado a proposta: o resultado
				// que chegar primeiro, de um lado ou do outro, é o que vale.
				log.Printf("cpf=%s Conecta não criou a proposta (status %d, %v, %s); usando o sistema antigo", cpf, statusEnvio, err, respEnvio)
				via, protocolo, err = "sistema_antigo", "", nil
			}
		}
	}

	// No sistema antigo, os registros que o CPF já tem separam o resultado
	// desta consulta (um registro novo ou atualizado).
	var antes []json.RawMessage
	erroAntes := ""
	if via == "sistema_antigo" {
		if rastrear {
			if antes, _, err = buscaRegistrosAntigo(r.Context(), cpf); err != nil {
				erroAntes = "cadastro enviado, mas não foi possível ler os resultados antes do envio (" + err.Error() + "); acompanhamento não iniciado"
			}
		}
		statusEnvio, respEnvio, err = enviaCadastroAntigo(r.Context(), cpf, nome, nasc, mae, telefone)
	}
	saida["via"] = via
	if err != nil {
		// Sem resposta não dá para saber se o sistema recebeu: não repetir às cegas.
		log.Printf("cpf=%s erro no envio (pode ter sido recebido): %v", cpf, err)
		saida["erro"] = "falha ao enviar o cadastro: " + err.Error() + ". O sistema pode ter recebido; confira em /resultado antes de reenviar"
		acompanhamento(EtapaErro, saida["erro"].(string))
		writeJSON(w, http.StatusFailedDependency, saida)
		return
	}

	saida["envio"] = map[string]any{"status": statusEnvio, "resposta": corpoComoJSON(respEnvio)}
	log.Printf("cpf=%s via=%s consulta=%d envio=%d protocolo=%s", cpf, via, statusConsulta, statusEnvio, protocolo)

	if statusEnvio < 200 || statusEnvio > 299 {
		saida["erro"] = fmt.Sprintf("o sistema respondeu %d ao envio do cadastro", statusEnvio)
		acompanhamento(EtapaErro, saida["erro"].(string))
		writeJSON(w, http.StatusFailedDependency, saida)
		return
	}
	saida["enviado"] = true
	desfecho = "enviado"
	if protocolo != "" {
		saida["protocolo"] = protocolo
	}
	if erroAntes != "" {
		acompanhamento(EtapaErro, erroAntes)
	} else if id := acompanhamento(EtapaAguardando, "cadastro enviado; aguardando o resultado do sistema"); id != "" {
		if via == "conecta" {
			go orq.AcompanharCom(id, cpf, nil, func(ctx context.Context, _ string) ([]json.RawMessage, error) {
				return conecta.BuscarPropostas(ctx, protocolo, protocolo)
			})
		} else {
			go orq.AcompanharCom(id, cpf, antes, func(ctx context.Context, cpf string) ([]json.RawMessage, error) {
				regs, _, err := buscaRegistrosAntigo(ctx, cpf)
				return regs, err
			})
		}
	}
	writeJSON(w, http.StatusOK, saida)
}

// consultaAntiga faz o GET /api/checkbem do sistema antigo (UPSTREAM_URL).
func consultaAntiga(ctx context.Context, cpf string) (int, []byte, error) {
	req, err := novaReqUpstream(ctx, http.MethodGet, "/api/checkbem?"+url.Values{"cpf": {cpf}}.Encode(), nil)
	if err != nil {
		return 0, nil, fmt.Errorf("erro ao montar a requisição")
	}
	return chamaUpstream(req)
}

// consultaLinha pergunta ao Conecta a operadora e a titularidade do número.
// Sem o Conecta configurado devolve nil; uma falha vem dentro, em Erro.
func consultaLinha(ctx context.Context, cpf, telefone string) *LinhaCliente {
	if conecta == nil {
		return nil
	}
	l := conecta.Linha(ctx, telefone, cpf)
	if l.Erro != "" {
		log.Printf("cpf=%s linha: %s", cpf, l.Erro)
	}
	return &l
}

// comLinha acrescenta operadora e titularidade aos dados do CPF, no mesmo
// objeto que o agente já lê ("consulta.resposta").
func comLinha(consulta []byte, l LinhaCliente) []byte {
	var m map[string]any
	if json.Unmarshal(consulta, &m) != nil {
		return consulta
	}
	m["operadora"], m["titular"], m["linha"] = l.Operadora, l.Titular, l
	return jsonSemEscape(m)
}

// enviaCadastroAntigo faz o POST /api/submit do sistema antigo (UPSTREAM_URL).
func enviaCadastroAntigo(ctx context.Context, cpf, nome, nasc, mae, telefone string) (int, []byte, error) {
	var corpoEnvio bytes.Buffer
	enc := json.NewEncoder(&corpoEnvio)
	enc.SetEscapeHTML(false)
	enc.Encode(struct {
		CPF         string `json:"cpf_consulta"`
		Nome        string `json:"nome_consulta"`
		Nasc        string `json:"nasc_consulta"`
		Mae         string `json:"mae_consulta"`
		Telefone    string `json:"telefone_mailing"`
		Colaborador string `json:"colaborador"`
		Supervisao  string `json:"supervisao"`
	}{cpf, nome, nasc, mae, telefone, colaborador, supervisao})

	req, err := novaReqUpstream(ctx, http.MethodPost, "/api/submit", &corpoEnvio)
	if err != nil {
		return 0, nil, fmt.Errorf("erro ao montar a requisição")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", strings.TrimRight(upstreamURL, "/"))
	return chamaUpstream(req)
}

// chamaUpstream executa a requisição e devolve status e corpo (até 1 MB).
func chamaUpstream(req *http.Request) (int, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	corpo, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, corpo, nil
}

// corpoComoJSON embute a resposta do sistema como JSON quando ela é JSON válido;
// caso contrário devolve o texto, para não quebrar a resposta ao chamador.
func corpoComoJSON(b []byte) any {
	if json.Valid(b) {
		return json.RawMessage(b)
	}
	return string(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		log.Printf("erro ao escrever a resposta: %v", err)
	}
}

// resultadoHandler busca a lista completa em /api/results e devolve só os
// registros do CPF pedido, exatamente como vieram do sistema.
//
//	GET /resultado?cpf=52998224725
//
// Resposta: {"cpf": "...", "origem": "sistema", "total": N, "resultados": [...]}.
// Sem registro para o CPF a resposta é 200 com total 0, para quem está
// aguardando o processamento.
//
// O sistema limpa a lista com o tempo. Quando o CPF não está mais nela (ou o
// sistema não responde) e há um resultado guardado no banco, devolve esse
// registro, no mesmo formato, com "origem": "cache" e "obtido_em".
func resultadoHandler(w http.ResponseWriter, r *http.Request) {
	if !autorizado(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "use GET")
		return
	}

	cpf := somenteDigitos(r.URL.Query().Get("cpf"))
	if len(cpf) != 11 {
		writeError(w, http.StatusBadRequest, "cpf deve ter 11 dígitos")
		return
	}

	achados, total, err := buscaRegistros(r.Context(), cpf)
	if err != nil {
		log.Printf("resultado cpf=%s erro: %v", cpf, err)
	}
	if err != nil || len(achados) == 0 {
		if g, ok := resultadoGuardado(r.Context(), cpf); ok {
			log.Printf("resultado cpf=%s fora da lista do sistema; devolvendo o guardado de %s", cpf, g.Em.Format(time.RFC3339))
			writeJSON(w, http.StatusOK, map[string]any{
				"cpf":        cpf,
				"origem":     "cache",
				"obtido_em":  g.Em,
				"total":      1,
				"resultados": []json.RawMessage{g.Resultado.Registro},
			})
			return
		}
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"cpf":        cpf,
		"origem":     "sistema",
		"total":      len(achados),
		"resultados": achados,
	})
	log.Printf("resultado cpf=%s total=%d de %d", cpf, len(achados), total)
}

// resultadoGuardado busca no banco o último resultado do CPF que tenha o
// registro original do sistema.
func resultadoGuardado(ctx context.Context, cpf string) (Guardado, bool) {
	c := cacheAtual()
	if c == nil {
		return Guardado{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	g, ok, err := c.BuscarResultado(ctx, cpf, limiteCache())
	if err != nil {
		log.Printf("resultado cpf=%s banco indisponível: %v", cpf, err)
		return Guardado{}, false
	}
	return g, ok && json.Valid(g.Resultado.Registro)
}

// buscaRegistros busca a lista completa em /api/results e devolve só os
// registros do CPF, byte a byte como vieram, e o total da lista.
func buscaRegistros(ctx context.Context, cpf string) ([]json.RawMessage, int, error) {
	if conecta != nil {
		regs, err := conecta.BuscarPropostas(ctx, cpf, "")
		if err == nil && len(regs) > 0 {
			return regs, len(regs), nil
		}
		if err != nil {
			log.Printf("resultado cpf=%s Conecta falhou (%v); lendo o sistema antigo", cpf, err)
		}
	}
	return buscaRegistrosAntigo(ctx, cpf)
}

// buscaRegistrosAntigo lê /api/results do sistema antigo (UPSTREAM_URL).
func buscaRegistrosAntigo(ctx context.Context, cpf string) ([]json.RawMessage, int, error) {
	req, err := novaReqUpstream(ctx, http.MethodGet, "/api/results", nil)
	if err != nil {
		return nil, 0, fmt.Errorf("erro ao montar a requisição")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("falha ao consultar o serviço: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("o serviço respondeu %d ao listar os resultados", resp.StatusCode)
	}

	// RawMessage mantém cada registro byte a byte (ordem das chaves, 90.0 etc.).
	var todos []json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&todos); err != nil {
		return nil, 0, fmt.Errorf("resposta inesperada do serviço: esperava uma lista JSON")
	}

	achados := []json.RawMessage{}
	for _, item := range todos {
		var reg struct {
			CPF any `json:"CPF ENVIADO"`
		}
		if json.Unmarshal(item, &reg) != nil || reg.CPF == nil {
			continue
		}
		if somenteDigitos(fmt.Sprint(reg.CPF)) == cpf {
			achados = append(achados, item)
		}
	}
	return achados, len(todos), nil
}

// autorizado confere o header X-API-Key (ou o login do painel) quando API_KEY
// está definida. Se devolver false, a resposta 401 já foi escrita.
func autorizado(w http.ResponseWriter, r *http.Request) bool {
	if apiKey != "" && !sessaoValida(r) && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), []byte(apiKey)) != 1 {
		writeError(w, http.StatusUnauthorized, "header X-API-Key ausente ou inválido")
		return false
	}
	return true
}

// novaReqUpstream monta uma requisição ao sistema com os mesmos headers do navegador.
// Accept-Encoding fica de fora de propósito: sem ele o Go negocia gzip sozinho
// e já entrega o corpo descompactado.
func novaReqUpstream(ctx context.Context, metodo, caminho string, corpo io.Reader) (*http.Request, error) {
	base := strings.TrimRight(upstreamURL, "/")
	req, err := http.NewRequestWithContext(ctx, metodo, base+caminho, corpo)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:160.0) Gecko/20100101 Firefox/160.0")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "pt-BR,pt;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Referer", base+"/dashboard/operador")
	req.Header.Set("Cookie", "active_theme=vercel")
	req.Header.Set("Priority", "u=0")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("Cache-Control", "no-cache")
	return req, nil
}

func somenteDigitos(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// cpfValido confere os dois dígitos verificadores de um CPF com 11 dígitos.
// Sequências repetidas (000.000.000-00, 111.111.111-11, ...) passam na conta
// mas não são CPFs reais, então são rejeitadas à parte.
func cpfValido(cpf string) bool {
	if len(cpf) != 11 || strings.Count(cpf, cpf[:1]) == 11 {
		return false
	}
	for _, n := range []int{9, 10} {
		soma := 0
		for i := 0; i < n; i++ {
			soma += int(cpf[i]-'0') * (n + 1 - i)
		}
		dv := soma * 10 % 11 % 10
		if int(cpf[n]-'0') != dv {
			return false
		}
	}
	return true
}

// normalizaTelefone devolve o celular no formato DDD + 9 dígitos (ex.: 11987654321).
// Aceita pontuação, espaços, o código do país (+55) e o zero de operadora na frente.
// Qualquer coisa que não termine como celular de 11 dígitos é rejeitada.
func normalizaTelefone(s string) (string, bool) {
	t := somenteDigitos(s)
	if len(t) == 13 && strings.HasPrefix(t, "55") {
		t = t[2:]
	}
	if len(t) == 12 && t[0] == '0' {
		t = t[1:]
	}
	if len(t) != 11 || t[0] == '0' || t[1] == '0' || t[2] != '9' {
		return "", false
	}
	return t, true
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"erro": msg})
}
