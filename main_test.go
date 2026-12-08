package main

import "testing"

func TestCPFValido(t *testing.T) {
	casos := map[string]bool{
		"52998224725": true,  // CPF de exemplo com dígitos corretos
		"11144477735": true,  // idem
		"52998224726": false, // segundo dígito verificador errado
		"52998224715": false, // primeiro dígito verificador errado
		"00000000000": false, // sequência repetida
		"11111111111": false, // sequência repetida
		"1234567890":  false, // 10 dígitos
		"":            false,
	}
	for cpf, quer := range casos {
		if got := cpfValido(cpf); got != quer {
			t.Errorf("cpfValido(%q) = %v, quer %v", cpf, got, quer)
		}
	}
}
