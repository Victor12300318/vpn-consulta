package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestPainelExigeLogin(t *testing.T) {
	t.Setenv("WORKSPACES_FILE", filepath.Join(t.TempDir(), "workspaces.json"))
	t.Setenv("MOCK_MODE", "true")
	apiKey = "segredo"
	defer func() { apiKey = "" }()
	mux := montaRotas()

	pede := func(metodo, alvo, corpo string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(metodo, alvo, strings.NewReader(corpo))
		if corpo != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}

	// Sem login: página redireciona, API e monitor respondem 401.
	if rec := pede("GET", "/", "", nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("GET / sem login = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	for _, alvo := range []string{"/api/workspaces", "/api/acompanhamentos", "/api/conversations/active", "/painel/cpf.js"} {
		if rec := pede("GET", alvo, "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s sem login = %d, quer 401", alvo, rec.Code)
		}
	}
	if rec := pede("GET", "/health", "", nil); rec.Code != 200 {
		t.Errorf("/health = %d, quer 200 sem login", rec.Code)
	}

	// Chave errada não entra.
	if rec := pede("POST", "/login", url.Values{"chave": {"errada"}}.Encode(), nil); rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
		t.Errorf("login com chave errada = %d", rec.Code)
	}

	// Chave certa gera o cookie, que libera tudo.
	rec := pede("POST", "/login", url.Values{"chave": {"segredo"}}.Encode(), nil)
	cookies := rec.Result().Cookies()
	if rec.Code != http.StatusSeeOther || len(cookies) != 1 || cookies[0].Value == "segredo" || !cookies[0].HttpOnly {
		t.Fatalf("login = %d, cookies = %+v", rec.Code, cookies)
	}
	if rec := pede("GET", "/", "", cookies[0]); rec.Code != 200 || !strings.Contains(rec.Body.String(), "/painel/cpf.js") {
		t.Errorf("GET / com login = %d", rec.Code)
	}
	for _, alvo := range []string{"/api/workspaces", "/api/acompanhamentos", "/painel/cpf.js"} {
		if rec := pede("GET", alvo, "", cookies[0]); rec.Code != 200 {
			t.Errorf("GET %s com login = %d, quer 200", alvo, rec.Code)
		}
	}
	// O /consultar aceita o login do painel no lugar do header.
	if rec := pede("GET", "/consultar?cpf=123", "", cookies[0]); rec.Code != http.StatusBadRequest {
		t.Errorf("/consultar com login = %d, quer 400 (passou da autenticação)", rec.Code)
	}
}
