package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Historico da sessao: tudo que o WolfTune fez desde que abriu.
type sessionEvent struct {
	When     string `json:"when"`
	Category string `json:"category"`
	Action   string `json:"action"`
	Detail   string `json:"detail"`
}

var (
	evMu    sync.Mutex
	evList  []sessionEvent
	evStart = time.Now()
)

func recordEvent(category, action, detail string) {
	evMu.Lock()
	defer evMu.Unlock()
	evList = append(evList, sessionEvent{
		When:     time.Now().Format("02/01/2006 15:04:05"),
		Category: category, Action: action, Detail: detail,
	})
}

func sessionEvents() []sessionEvent {
	evMu.Lock()
	defer evMu.Unlock()
	out := make([]sessionEvent, len(evList))
	copy(out, evList)
	return out
}

func reportText() string {
	var b strings.Builder
	b.WriteString("WolfTune — relatório da sessão\n")
	b.WriteString(fmt.Sprintf("Sessão aberta em: %s\n", evStart.Format("02/01/2006 15:04:05")))
	b.WriteString(fmt.Sprintf("Relatório gerado em: %s\n", time.Now().Format("02/01/2006 15:04:05")))
	free, total := freeSpace("C:")
	if total > 0 {
		b.WriteString(fmt.Sprintf("Disco C: %s livres de %s\n", fmtSize(int64(free)), fmtSize(int64(total))))
	}
	b.WriteString("\n--- O que foi feito nesta sessão ---\n")
	evs := sessionEvents()
	if len(evs) == 0 {
		b.WriteString("(nada ainda — só abriu o programa)\n")
	}
	for _, e := range evs {
		b.WriteString(fmt.Sprintf("[%s] %s — %s", e.When, e.Category, e.Action))
		if e.Detail != "" {
			b.WriteString(": " + e.Detail)
		}
		b.WriteString("\n")
	}
	cmds := psCommands()
	if len(cmds) > 0 {
		b.WriteString("\n--- Comandos PowerShell executados (transparência) ---\n")
		for i, c := range cmds {
			b.WriteString(fmt.Sprintf("%d) %s\n", i+1, c))
		}
	}
	b.WriteString("\nWolfTune nunca apaga sem você marcar, não envia dados pra internet,\n")
	b.WriteString("não \"limpa RAM\" e não desativa antivírus.\n")
	return b.String()
}
