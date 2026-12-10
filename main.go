package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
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

	client = &http.Client{Timeout: 15 * time.Second}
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

	http.HandleFunc("/consultar", consultarHandler)
	http.HandleFunc("/resultado", resultadoHandler)

	log.Printf("escutando em %s -> %s", listenAddr, upstreamURL)
	log.Fatal(http.ListenAndServe(listenAddr, nil))
}

// consultarHandler recebe o CPF e repassa a consulta para /api/checkbem.
//
//	GET  /consultar?cpf=52998224725
//	POST /consultar   {"cpf": "529.982.247-25"}
//
// Se API_KEY estiver definida, toda requisição precisa do header X-API-Key.
// A saída para o upstream respeita HTTP_PROXY/HTTPS_PROXY (ex.: socks5://consulta-vpn:1080),
// que é como o serviço alcança a rede da VPN quando roda na VPS.
func consultarHandler(w http.ResponseWriter, r *http.Request) {
	if !autorizado(w, r) {
		return
	}

	var cpf string

	switch r.Method {
	case http.MethodGet:
		cpf = r.URL.Query().Get("cpf")
	case http.MethodPost:
		var body struct {
			CPF string `json:"cpf"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "corpo JSON inválido, esperado {\"cpf\": \"...\"}")
			return
		}
		cpf = body.CPF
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

	req, err := novaReqUpstream(r.Context(), "/api/checkbem?"+url.Values{"cpf": {cpf}}.Encode())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "erro ao montar a requisição")
		return
	}

	resp, err := client.Do(req)
	if err != nil {
		log.Printf("cpf=%s erro: %v", cpf, err)
		writeError(w, http.StatusBadGateway, "falha ao consultar o serviço: "+err.Error())
		return
	}
	defer resp.Body.Close()

	// Devolve status, content-type e corpo exatamente como vieram.
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("cpf=%s erro ao repassar resposta: %v", cpf, err)
	}
	log.Printf("cpf=%s status=%d", cpf, resp.StatusCode)
}

// resultadoHandler busca a lista completa em /api/results e devolve só os
// registros do CPF pedido, exatamente como vieram do sistema.
//
//	GET /resultado?cpf=52998224725
//
// Resposta: {"cpf": "...", "total": N, "resultados": [...]}. Sem registro para o
// CPF a resposta é 200 com total 0, para quem está aguardando o processamento.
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

	req, err := novaReqUpstream(r.Context(), "/api/results")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "erro ao montar a requisição")
		return
	}

	resp, err := client.Do(req)
	if err != nil {
		log.Printf("resultado cpf=%s erro: %v", cpf, err)
		writeError(w, http.StatusBadGateway, "falha ao consultar o serviço: "+err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("resultado cpf=%s status do serviço=%d", cpf, resp.StatusCode)
		writeError(w, http.StatusBadGateway, fmt.Sprintf("o serviço respondeu %d ao listar os resultados", resp.StatusCode))
		return
	}

	// RawMessage mantém cada registro byte a byte (ordem das chaves, 90.0 etc.).
	var todos []json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&todos); err != nil {
		log.Printf("resultado cpf=%s resposta inesperada: %v", cpf, err)
		writeError(w, http.StatusBadGateway, "resposta inesperada do serviço: esperava uma lista JSON")
		return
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

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]any{
		"cpf":        cpf,
		"total":      len(achados),
		"resultados": achados,
	})
	log.Printf("resultado cpf=%s total=%d de %d", cpf, len(achados), len(todos))
}

// autorizado confere o header X-API-Key quando API_KEY está definida.
// Se devolver false, a resposta 401 já foi escrita.
func autorizado(w http.ResponseWriter, r *http.Request) bool {
	if apiKey != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), []byte(apiKey)) != 1 {
		writeError(w, http.StatusUnauthorized, "header X-API-Key ausente ou inválido")
		return false
	}
	return true
}

// novaReqUpstream monta um GET para o sistema com os mesmos headers do navegador.
// Accept-Encoding fica de fora de propósito: sem ele o Go negocia gzip sozinho
// e já entrega o corpo descompactado.
func novaReqUpstream(ctx context.Context, caminho string) (*http.Request, error) {
	base := strings.TrimRight(upstreamURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+caminho, nil)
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
