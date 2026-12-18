package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIntervaloPeriodo(t *testing.T) {
	casos := []struct{ periodo, data, ini, fim, passo string }{
		{"dia", "2026-12-18", "2026-12-18", "2026-12-19", "hour"},
		{"semana", "2026-12-18", "2026-12-14", "2026-12-21", "day"}, // sexta
		{"semana", "2026-12-20", "2026-12-14", "2026-12-21", "day"}, // domingo
		{"semana", "2026-12-21", "2026-12-21", "2026-12-28", "day"}, // segunda
		{"mes", "2026-12-18", "2026-12-01", "2027-01-01", "day"},
	}
	for _, c := range casos {
		data, _ := time.Parse(time.DateOnly, c.data)
		ini, fim, passo, ok := intervaloPeriodo(c.periodo, data)
		if !ok || ini.Format(time.DateOnly) != c.ini || fim.Format(time.DateOnly) != c.fim || passo != c.passo {
			t.Errorf("%s %s = %s a %s por %s", c.periodo, c.data, ini, fim, passo)
		}
	}
}

func pedeDesempenho(query string) (int, map[string]any) {
	rec := httptest.NewRecorder()
	desempenhoHandler(rec, httptest.NewRequest(http.MethodGet, "/api/desempenho?"+query, nil))
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestDesempenhoHandler(t *testing.T) {
	if code, _ := pedeDesempenho("periodo=dia&data=2026-12-18"); code != http.StatusServiceUnavailable {
		t.Errorf("sem banco = %d, quer 503", code)
	}
	c := usaCache(t)
	for _, q := range []string{"periodo=ano&data=2026-12-18", "periodo=dia&data=18/12/2026", ""} {
		if code, _ := pedeDesempenho(q); code != http.StatusBadRequest {
			t.Errorf("%q = %d, quer 400", q, code)
		}
	}
	c.pontos = []PontoDesempenho{
		{"2026-12-15T00:00", Contagem{5, 4, 2, 2, 1}},
		{"2026-12-18T00:00", Contagem{3, 3, 1, 1, 1}},
	}
	code, out := pedeDesempenho("periodo=semana&data=2026-12-18")
	total, _ := out["total"].(map[string]any)
	if code != 200 || len(out["pontos"].([]any)) != 7 || out["inicio"] != "2026-12-14" || out["fim"] != "2026-12-20" ||
		total["consultados"] != 8.0 || total["digitados"] != 7.0 || total["aprovados"] != 3.0 || total["reprovados"] != 3.0 || total["sem_resultado"] != 2.0 {
		t.Errorf("status = %d, resposta = %v", code, out)
	}
}

// testaDesempenhoPostgres roda dentro de TestCachePostgres, no schema de teste.
func testaDesempenhoPostgres(t *testing.T, c *cachePostgres) {
	ctx := context.Background()
	if _, err := c.db.Exec(ctx, `
		TRUNCATE consultas_cpf, consultas_cpf_log;
		INSERT INTO consultas_cpf (cpf, elegivel) VALUES ('1', true), ('2', false), ('3', NULL);
		INSERT INTO consultas_cpf_log (cpf, origem, desfecho, em) VALUES
			('1', 'sistema', 'enviado',             '2026-12-18 09:10-03'),
			('1', 'cache',   'ELEGIVEL',            '2026-12-18 15:00-03'), -- repetido: conta uma vez
			('2', 'cache',   'INELEGIVEL',          '2026-12-18 09:50-03'), -- do banco: não foi digitado
			('3', 'sistema', 'enviado',             '2026-12-18 23:30-03'), -- já é dia 19 em UTC
			('4', 'sistema', 'consulta_incompleta', '2026-12-17 23:59-03'); -- véspera`); err != nil {
		t.Fatal(err)
	}
	soma := func(periodo string) ([]PontoDesempenho, Contagem) {
		ini, fim, passo, _ := intervaloPeriodo(periodo, time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC))
		pontos, desde, err := c.Desempenho(ctx, ini, fim, passo)
		if err != nil || desde == nil {
			t.Fatalf("Desempenho(%s): %v, desde %v", periodo, err, desde)
		}
		return completaPontos(ini, fim, passo, pontos)
	}
	pontos, total := soma("dia")
	if total != (Contagem{3, 2, 1, 1, 1}) || len(pontos) != 24 || pontos[9].Consultados != 2 || pontos[23].Consultados != 1 {
		t.Errorf("dia: total = %+v, pontos = %+v", total, pontos)
	}
	pontos, total = soma("semana")
	if total != (Contagem{4, 2, 1, 1, 2}) || pontos[3].Consultados != 1 || pontos[4].Consultados != 3 {
		t.Errorf("semana: total = %+v, pontos = %+v", total, pontos)
	}
	if _, total = soma("mes"); total.Consultados != 4 {
		t.Errorf("mês: total = %+v", total)
	}
}
