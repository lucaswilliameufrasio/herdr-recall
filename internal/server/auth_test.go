package server

import "testing"

func TestFixedEqualIgnoresLengthInTheCompare(t *testing.T) {
	if !fixedEqual("mesmo-valor", "mesmo-valor") {
		t.Fatal("iguais foram recusados")
	}
	if fixedEqual("curto", "muito-mais-longo") {
		t.Fatal("tamanhos diferentes foram aceitos")
	}
	if fixedEqual("", "token") || fixedEqual("token", "") || fixedEqual("", "") {
		t.Fatal("vazio foi aceito")
	}
}
