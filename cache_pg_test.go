package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// Roda contra um PostgreSQL de verdade quando TEST_DATABASE_URL está definida
// (ex.: postgres://teste:teste@localhost:5432/teste?sslmode=disable).
// Usa um schema próprio e o apaga no fim.
func TestCachePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL não definida")
	}
	ctx := context.Background()
	c, err := abrirCachePostgres(ctx, dsn+sepParam(dsn)+"search_path=teste_cache")
	if err != nil {
		// o schema ainda não existe: cria e tenta de novo
		base, err2 := abrirCachePostgres(ctx, dsn)
		if err2 != nil {
			t.Fatalf("conectar: %v / %v", err, err2)
		}
		base.db.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS teste_cache`)
		base.db.Close()
		if c, err = abrirCachePostgres(ctx, dsn+sepParam(dsn)+"search_path=teste_cache"); err != nil {
			t.Fatalf("conectar no schema de teste: %v", err)
		}
	}
	defer func() { c.db.Exec(ctx, `DROP SCHEMA teste_cache CASCADE`); c.db.Close() }()

	// O esquema pode ser criado de novo sem erro (cada início do serviço faz isso).
	if _, err := c.db.Exec(ctx, esquemaCache); err != nil {
		t.Fatalf("esquema repetido: %v", err)
	}

	cpf := "52998224725"
	if _, ok, err := c.BuscarResultado(ctx, cpf, time.Time{}); ok || err != nil {
		t.Fatalf("CPF novo: ok=%v err=%v", ok, err)
	}
	if err := c.SalvarConsulta(ctx, cpf, "11987654321", "FULANO", "01/02/1990", "MARIA", []byte(consultaOK)); err != nil {
		t.Fatalf("SalvarConsulta: %v", err)
	}
	// Só a consulta, sem resultado: ainda não há o que reaproveitar.
	if _, ok, _ := c.BuscarResultado(ctx, cpf, time.Time{}); ok {
		t.Fatal("achou resultado sem score guardado")
	}
	reg := []byte(regInsucesso)
	if err := c.SalvarResultado(ctx, cpf, ResultadoCPF{Elegivel: false, StatusProposta: "insucesso", Observacao: "Perfil Pré-Pago.", Registro: reg}); err != nil {
		t.Fatalf("SalvarResultado: %v", err)
	}
	if err := c.SalvarResultado(ctx, cpf, ResultadoCPF{Elegivel: true, StatusProposta: "sucesso", Score: "90", Registro: reg}); err != nil {
		t.Fatalf("SalvarResultado de novo (upsert): %v", err)
	}
	g, ok, err := c.BuscarResultado(ctx, cpf, time.Time{}) // "sempre": data zero
	r := g.Resultado
	if err != nil || !ok || !r.Elegivel || r.Score != "90" || time.Since(g.Em) > time.Minute {
		t.Fatalf("BuscarResultado = %+v em %s ok=%v err=%v", r, g.Em, ok, err)
	}
	var cons map[string]string
	if json.Unmarshal(g.Consulta, &cons) != nil || cons["nome_mae"] != "MARIA DE TAL" {
		t.Errorf("resposta da consulta não voltou: %s", g.Consulta)
	}
	if final, res := avaliaRegistro(r.Registro); !final || res.Observacao == "" {
		t.Errorf("registro jsonb não voltou igual: %s", r.Registro)
	}
	if _, ok, _ := c.BuscarResultado(ctx, cpf, time.Now().Add(time.Hour)); ok {
		t.Error("validade não foi respeitada")
	}
	// SalvarConsulta depois do resultado não apaga o resultado.
	c.SalvarConsulta(ctx, cpf, "11999998888", "FULANO", "01/02/1990", "MARIA", []byte(consultaOK))
	if _, ok, _ := c.BuscarResultado(ctx, cpf, time.Time{}); !ok {
		t.Error("SalvarConsulta apagou o resultado")
	}
	if err := c.Registrar(ctx, cpf, "11987654321", "4521", "cache", "ELEGIVEL"); err != nil {
		t.Errorf("Registrar: %v", err)
	}
	testaDesempenhoPostgres(t, c)
}

func sepParam(dsn string) string {
	for _, ch := range dsn {
		if ch == '?' {
			return "&"
		}
	}
	return "?"
}
