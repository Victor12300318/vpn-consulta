package main

import (
	"context"
	"log"
	"net/http"
	"time"
)

// fusoPainel é o fuso em que os dias do painel começam e terminam.
const fusoPainel = "America/Sao_Paulo"

// Contagem é de CPFs distintos: um CPF consultado várias vezes no período
// conta uma vez, no momento da primeira consulta.
type Contagem struct {
	Consultados  int `json:"consultados"`
	Digitados    int `json:"digitados"`     // cadastro enviado ao sistema no período
	Aprovados    int `json:"aprovados"`     // último resultado guardado: elegível
	Reprovados   int `json:"reprovados"`    // último resultado guardado: inelegível
	SemResultado int `json:"sem_resultado"` // ainda processando, ou a análise falhou
}

// PontoDesempenho é a contagem de uma hora ou de um dia (horário de Brasília).
type PontoDesempenho struct {
	Em string `json:"em"` // "2006-01-02T15:04"
	Contagem
}

const formatoPonto = "2006-01-02T15:04"

// intervaloPeriodo devolve o início e o fim (exclusivo) do dia, da semana
// (segunda a domingo) ou do mês que contém data, e o passo dos pontos.
func intervaloPeriodo(periodo string, data time.Time) (ini, fim time.Time, passo string, ok bool) {
	dia := time.Date(data.Year(), data.Month(), data.Day(), 0, 0, 0, 0, time.UTC)
	switch periodo {
	case "dia":
		return dia, dia.AddDate(0, 0, 1), "hour", true
	case "semana":
		ini = dia.AddDate(0, 0, -(int(dia.Weekday())+6)%7)
		return ini, ini.AddDate(0, 0, 7), "day", true
	case "mes":
		ini = dia.AddDate(0, 0, 1-dia.Day())
		return ini, ini.AddDate(0, 1, 0), "day", true
	}
	return ini, fim, "", false
}

// completaPontos inclui as horas ou os dias sem nenhuma consulta e soma o total.
func completaPontos(ini, fim time.Time, passo string, pontos []PontoDesempenho) ([]PontoDesempenho, Contagem) {
	porHora := map[string]Contagem{}
	var total Contagem
	for _, p := range pontos {
		porHora[p.Em] = p.Contagem
		total.Consultados += p.Consultados
		total.Digitados += p.Digitados
		total.Aprovados += p.Aprovados
		total.Reprovados += p.Reprovados
		total.SemResultado += p.SemResultado
	}
	out := []PontoDesempenho{}
	for t := ini; t.Before(fim); {
		chave := t.Format(formatoPonto)
		out = append(out, PontoDesempenho{chave, porHora[chave]})
		if passo == "hour" {
			t = t.Add(time.Hour)
		} else {
			t = t.AddDate(0, 0, 1)
		}
	}
	return out, total
}

// desempenhoHandler soma as consultas guardadas no banco.
//
//	GET /api/desempenho?periodo=dia|semana|mes&data=2026-12-18
func desempenhoHandler(w http.ResponseWriter, r *http.Request) {
	data, err := time.Parse(time.DateOnly, r.URL.Query().Get("data"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "data inválida: use AAAA-MM-DD")
		return
	}
	ini, fim, passo, ok := intervaloPeriodo(r.URL.Query().Get("periodo"), data)
	if !ok {
		writeError(w, http.StatusBadRequest, "periodo deve ser dia, semana ou mes")
		return
	}
	c := cacheAtual()
	if c == nil {
		writeError(w, http.StatusServiceUnavailable, "o banco de dados não está conectado: defina DB_PASSWORD ou DATABASE_URL")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	pontos, desde, err := c.Desempenho(ctx, ini, fim, passo)
	if err != nil {
		log.Printf("desempenho: %v", err)
		writeError(w, http.StatusBadGateway, "falha ao ler o banco de dados")
		return
	}
	pontos, total := completaPontos(ini, fim, passo, pontos)
	writeJSON(w, http.StatusOK, map[string]any{
		"inicio": ini.Format(time.DateOnly),
		"fim":    fim.AddDate(0, 0, -1).Format(time.DateOnly), // último dia incluído
		"desde":  desde,
		"total":  total,
		"pontos": pontos,
	})
}

// Desempenho conta os CPFs entre ini e fim (horário de Brasília), agrupados
// por hora ou por dia, e devolve a data da primeira consulta guardada.
func (c *cachePostgres) Desempenho(ctx context.Context, ini, fim time.Time, passo string) ([]PontoDesempenho, *time.Time, error) {
	linhas, err := c.db.Query(ctx, `
		WITH periodo AS (
			SELECT cpf, min(em) AS primeira, bool_or(origem = 'sistema' AND desfecho = 'enviado') AS digitado
			FROM consultas_cpf_log
			WHERE em >= $1::text::timestamp AT TIME ZONE $3::text
			  AND em <  $2::text::timestamp AT TIME ZONE $3::text
			GROUP BY cpf
		)
		SELECT to_char(date_trunc($4::text, p.primeira AT TIME ZONE $3::text), 'YYYY-MM-DD"T"HH24:MI'),
		       count(*),
		       count(*) FILTER (WHERE p.digitado),
		       count(*) FILTER (WHERE c.elegivel),
		       count(*) FILTER (WHERE NOT c.elegivel),
		       count(*) FILTER (WHERE c.elegivel IS NULL)
		FROM periodo p LEFT JOIN consultas_cpf c USING (cpf)
		GROUP BY 1 ORDER BY 1`,
		ini.Format(time.DateOnly), fim.Format(time.DateOnly), fusoPainel, passo)
	if err != nil {
		return nil, nil, err
	}
	defer linhas.Close()
	var pontos []PontoDesempenho
	for linhas.Next() {
		var p PontoDesempenho
		if err := linhas.Scan(&p.Em, &p.Consultados, &p.Digitados, &p.Aprovados, &p.Reprovados, &p.SemResultado); err != nil {
			return nil, nil, err
		}
		pontos = append(pontos, p)
	}
	if err := linhas.Err(); err != nil {
		return nil, nil, err
	}
	var desde *time.Time
	err = c.db.QueryRow(ctx, `SELECT min(em) FROM consultas_cpf_log`).Scan(&desde)
	return pontos, desde, err
}
