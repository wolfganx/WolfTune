package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Transparencia: todo comando PowerShell que mexe no sistema fica registrado
// e aparece no log da interface e no relatorio da sessao.
var (
	psMu      sync.Mutex
	psCmdLog  []string
	maxPSLog  = 200
	errNaoWin = fmt.Errorf("isto só roda no Windows; aqui é só teste")
)

func logPSCommand(script string) {
	psMu.Lock()
	defer psMu.Unlock()
	psCmdLog = append(psCmdLog, script)
	if len(psCmdLog) > maxPSLog {
		psCmdLog = psCmdLog[len(psCmdLog)-maxPSLog:]
	}
}

func psCommands() []string {
	psMu.Lock()
	defer psMu.Unlock()
	out := make([]string, len(psCmdLog))
	copy(out, psCmdLog)
	return out
}

// runPS roda um script PowerShell com timeout e devolve a saida (stdout+stderr).
// O comando fica visivel no log antes de rodar.
func runPS(script string, timeout time.Duration) (string, error) {
	logPSCommand(script)
	if runtime.GOOS != "windows" {
		return "", errNaoWin
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-Command", script)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return s, fmt.Errorf("demorou demais e foi interrompido (%s). Tenta de novo ou fecha os programas abertos.", timeout)
	}
	if err != nil {
		if s != "" {
			return s, fmt.Errorf("%s", primeiraLinha(s))
		}
		return s, err
	}
	return s, nil
}

func primeiraLinha(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// psQuote escapa uma string pra uso dentro de aspas simples do PowerShell.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
