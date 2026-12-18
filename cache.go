package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Cache guarda as consultas e os resultados de score já obtidos, para que um
// CPF repetido seja respondido sem consultar nem reenviar ao sistema.
type Cache interface {
	// BuscarResultado devolve o último resultado finalizado do CPF obtido a
	// partir de desde (zero: qualquer data), junto com a resposta de
	// /api/checkbem guardada. Sem uma das duas, ok é false.
	BuscarResultado(ctx context.Context, cpf string, desde time.Time) (g Guardado, ok bool, err error)
	// SalvarConsulta guarda os dados devolvidos por /api/checkbem.
	SalvarConsulta(ctx context.Context, cpf, telefone, nome, nasc, mae string, resposta json.RawMessage) error
	// SalvarResultado guarda o resultado finalizado do score.
	SalvarResultado(ctx context.Context, cpf string, r ResultadoCPF) error
	// Registrar anota cada chamada ao /consultar: de onde veio a resposta e como terminou.
	Registrar(ctx context.Context, cpf, telefone, conversationID, origem, desfecho string) error
	// Desempenho conta os CPFs consultados no período (ver desempenho.go).
	Desempenho(ctx context.Context, ini, fim time.Time, passo string) (pontos []PontoDesempenho, desde *time.Time, err error)
}

// O cache fica vazio (nil) sem banco configurado ou enquanto a conexão não
// sai: aí tudo segue direto no sistema, como antes.
var cacheAtivo atomic.Pointer[cacheCaixa]

type cacheCaixa struct{ Cache }

func cacheAtual() Cache {
	if c := cacheAtivo.Load(); c != nil {
		return c.Cache
	}
	return nil
}

func definirCache(c Cache) {
	if c == nil {
		cacheAtivo.Store(nil)
		return
	}
	cacheAtivo.Store(&cacheCaixa{c})
}

// validadeCache é por quanto tempo um resultado guardado é reaproveitado.
// CACHE_VALIDADE: "sempre" (padrão), "30d", "12h", "90m"...
var validadeCache = lerValidade(getenv("CACHE_VALIDADE", "sempre"))

func lerValidade(v string) time.Duration {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "sempre" || v == "0" {
		return 0
	}
	if dias, ok := strings.CutSuffix(v, "d"); ok {
		if n, err := strconv.Atoi(dias); err == nil && n > 0 {
			return time.Duration(n) * 24 * time.Hour
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	log.Printf("aviso: CACHE_VALIDADE %q inválida, usando \"sempre\"", v)
	return 0
}

// conectaCacheAoFundo tenta o PostgreSQL em segundo plano até conseguir: o
// banco do compose pode subir depois deste serviço. Até lá as consultas vão
// direto ao sistema. dsn vazio usa PGHOST, PGUSER, PGPASSWORD, PGDATABASE.
func conectaCacheAoFundo(dsn string) {
	go func() {
		espera := 2 * time.Second
		for tentativa := 1; ; tentativa++ {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			c, err := abrirCachePostgres(ctx, dsn)
			cancel()
			if err == nil {
				definirCache(c)
				log.Printf("cache de consultas no PostgreSQL ativo (validade: %s)", textoValidade())
				return
			}
			if tentativa == 1 || tentativa%10 == 0 {
				log.Printf("ERRO: PostgreSQL indisponível, consultas seguem sem cache (tentativa %d): %v", tentativa, err)
			}
			time.Sleep(espera)
			espera = min(espera*2, time.Minute)
		}
	}()
}

func textoValidade() string {
	if validadeCache == 0 {
		return "sempre"
	}
	return validadeCache.String()
}

// atrasoCallbackCache segura o callback de um resultado vindo do cache, que
// senão chegaria ao n8n antes de o agente terminar o turno.
// CACHE_ATRASO_CALLBACK: padrão 20s; "0" envia na hora.
var atrasoCallbackCache = func() time.Duration {
	v := strings.TrimSpace(getenv("CACHE_ATRASO_CALLBACK", "20s"))
	if v == "0" {
		return 0
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	return 20 * time.Second
}()

// limiteCache é a data mais antiga de resultado que ainda vale.
func limiteCache() time.Time {
	if validadeCache == 0 {
		return time.Time{}
	}
	return time.Now().Add(-validadeCache)
}

// Guardado é o que o banco devolve de um CPF já consultado.
type Guardado struct {
	Resultado ResultadoCPF
	Em        time.Time       // quando o resultado foi obtido
	Consulta  json.RawMessage // resposta de /api/checkbem (nome, nascimento, mãe)
}

const esquemaCache = `
CREATE TABLE IF NOT EXISTS consultas_cpf (
	cpf               text PRIMARY KEY,
	telefone          text,
	nome              text,
	data_nascimento   text,
	nome_mae          text,
	resposta_consulta jsonb,
	consultado_em     timestamptz,
	elegivel          boolean,
	status_proposta   text,
	score             text,
	observacao        text,
	registro          jsonb,
	resultado_em      timestamptz,
	atualizado_em     timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS consultas_cpf_log (
	id              bigserial PRIMARY KEY,
	cpf             text NOT NULL,
	telefone        text,
	conversation_id text,
	origem          text NOT NULL,
	desfecho        text NOT NULL,
	em              timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS consultas_cpf_log_cpf ON consultas_cpf_log (cpf, em DESC);
CREATE INDEX IF NOT EXISTS consultas_cpf_log_em ON consultas_cpf_log (em);
`

type cachePostgres struct{ db *pgxpool.Pool }

// abrirCachePostgres conecta e cria as tabelas, se ainda não existirem.
func abrirCachePostgres(ctx context.Context, url string) (*cachePostgres, error) {
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, esquemaCache); err != nil {
		db.Close()
		return nil, fmt.Errorf("criar tabelas: %w", err)
	}
	return &cachePostgres{db}, nil
}

func (c *cachePostgres) BuscarResultado(ctx context.Context, cpf string, desde time.Time) (Guardado, bool, error) {
	var (
		g                  Guardado
		registro, consulta []byte
	)
	r := &g.Resultado
	err := c.db.QueryRow(ctx, `
		SELECT elegivel, coalesce(status_proposta, ''), coalesce(score, ''), coalesce(observacao, ''),
		       registro, resultado_em, resposta_consulta
		FROM consultas_cpf
		WHERE cpf = $1 AND resultado_em IS NOT NULL AND resultado_em >= $2 AND resposta_consulta IS NOT NULL`,
		cpf, desde).Scan(&r.Elegivel, &r.StatusProposta, &r.Score, &r.Observacao, &registro, &g.Em, &consulta)
	if err == pgx.ErrNoRows {
		return Guardado{}, false, nil
	}
	if err != nil {
		return Guardado{}, false, err
	}
	r.Registro, g.Consulta = registro, consulta
	return g, true, nil
}

func (c *cachePostgres) SalvarConsulta(ctx context.Context, cpf, telefone, nome, nasc, mae string, resposta json.RawMessage) error {
	_, err := c.db.Exec(ctx, `
		INSERT INTO consultas_cpf (cpf, telefone, nome, data_nascimento, nome_mae, resposta_consulta, consultado_em, atualizado_em)
		VALUES ($1, $2, $3, $4, $5, $6, now(), now())
		ON CONFLICT (cpf) DO UPDATE SET
			telefone = excluded.telefone, nome = excluded.nome, data_nascimento = excluded.data_nascimento,
			nome_mae = excluded.nome_mae, resposta_consulta = excluded.resposta_consulta,
			consultado_em = now(), atualizado_em = now()`,
		cpf, telefone, nome, nasc, mae, jsonOuNulo(resposta))
	return err
}

func (c *cachePostgres) SalvarResultado(ctx context.Context, cpf string, r ResultadoCPF) error {
	_, err := c.db.Exec(ctx, `
		INSERT INTO consultas_cpf (cpf, elegivel, status_proposta, score, observacao, registro, resultado_em, atualizado_em)
		VALUES ($1, $2, $3, $4, $5, $6, now(), now())
		ON CONFLICT (cpf) DO UPDATE SET
			elegivel = excluded.elegivel, status_proposta = excluded.status_proposta, score = excluded.score,
			observacao = excluded.observacao, registro = excluded.registro,
			resultado_em = now(), atualizado_em = now()`,
		cpf, r.Elegivel, r.StatusProposta, r.Score, r.Observacao, jsonOuNulo(r.Registro))
	return err
}

func (c *cachePostgres) Registrar(ctx context.Context, cpf, telefone, conversationID, origem, desfecho string) error {
	_, err := c.db.Exec(ctx, `
		INSERT INTO consultas_cpf_log (cpf, telefone, conversation_id, origem, desfecho) VALUES ($1, $2, $3, $4, $5)`,
		cpf, telefone, conversationID, origem, desfecho)
	return err
}

// jsonOuNulo passa o JSON como texto para a coluna jsonb, ou NULL se inválido.
func jsonOuNulo(b []byte) any {
	if len(b) == 0 || !json.Valid(b) {
		return nil
	}
	return string(b)
}

// guardar chama fn no cache, se houver, sem deixar uma falha do banco
// atrapalhar a consulta: o erro só vai para o log.
func guardar(oque string, fn func(ctx context.Context, c Cache) error) {
	c := cacheAtual()
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := fn(ctx, c); err != nil {
		log.Printf("cache: falha ao %s: %v", oque, err)
	}
}
