package main

import (
	"strings"
	"testing"
)

func TestPSQuote(t *testing.T) {
	if got := psQuote("a'b"); got != "'a''b'" {
		t.Fatalf("psQuote = %s", got)
	}
	if got := psQuote("simples"); got != "'simples'" {
		t.Fatalf("psQuote = %s", got)
	}
}

func TestReportTextRegistraEventoEComando(t *testing.T) {
	recordEvent("Teste", "Evento de teste", "detalhe")
	logPSCommand("Get-Process # teste")
	txt := reportText()
	for _, want := range []string{"WolfTune", "Evento de teste", "Get-Process # teste", "não envia dados"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("relatório sem %q:\n%s", want, txt)
		}
	}
}
