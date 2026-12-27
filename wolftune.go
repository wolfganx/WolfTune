package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// WolfTune etapa 1: categorias novas sobre a base do LimpezaSSD v8.
func registerWolfTune(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	registerScan(mux, auth)
	registerRemoval(mux, auth)
	registerOptimize(mux, auth)
	registerHealth(mux, auth)

	mux.HandleFunc("/api/report", auth(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"events":   sessionEvents(),
			"commands": psCommands(),
		})
	}))
	mux.HandleFunc("/api/report.txt", auth(func(w http.ResponseWriter, r *http.Request) {
		name := fmt.Sprintf("WolfTune-relatorio-%s.txt", time.Now().Format("20060102-1504"))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename="+name)
		fmt.Fprint(w, reportText())
		recordEvent("Relatório", "Relatório salvo", name)
	}))
}
