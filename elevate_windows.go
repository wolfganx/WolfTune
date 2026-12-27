//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ensureAdmin: o manifesto UAC ja pede administrador ao abrir. Isto e a rede
// de seguranca caso o .exe rode sem o manifesto: reabre elevado uma unica vez.
// Retorna true se reabriu (esta instancia deve fechar).
func ensureAdmin() bool {
	if isAdmin() {
		return false
	}
	for _, a := range os.Args[1:] {
		if a == "/elevado" {
			return false // ja tentou; segue sem admin, a interface avisa
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	ps := fmt.Sprintf("Start-Process -FilePath '%s' -ArgumentList '/elevado' -Verb RunAs",
		strings.ReplaceAll(exe, "'", "''"))
	if err := exec.Command("powershell", "-NoProfile", "-Command", ps).Start(); err != nil {
		return false
	}
	return true
}
