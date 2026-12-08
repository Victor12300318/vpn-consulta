package main

import (
	"crypto/subtle"
	"encoding/json"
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
	if apiKey != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), []byte(apiKey)) != 1 {
		writeError(w, http.StatusUnauthorized, "header X-API-Key ausente ou inválido")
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

	target := strings.TrimRight(upstreamURL, "/") + "/api/checkbem?" + url.Values{"cpf": {cpf}}.Encode()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "erro ao montar a requisição")
		return
	}

	// Mesmos headers do curl original. Accept-Encoding fica de fora de propósito:
	// sem ele o Go negocia gzip sozinho e já entrega o corpo descompactado.
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:160.0) Gecko/20100101 Firefox/160.0")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "pt-BR,pt;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Referer", strings.TrimRight(upstreamURL, "/")+"/dashboard/operador")
	req.Header.Set("Cookie", "active_theme=vercel")
	req.Header.Set("Priority", "u=0")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("Cache-Control", "no-cache")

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

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"erro": msg})
}
