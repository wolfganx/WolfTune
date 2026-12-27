package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ---- v8: classificacao por risco, simulacao (dry-run) e crescimento recente ----

// classifyRisk: "seguro" (cache/temp que recria sozinho, vem marcado),
// "conferir" (pode fazer falta; vem desmarcado) ou "sistema" (mexe no
// Windows/recuperacao; vem desmarcado e pede leitura da descricao).
func classifyRisk(it DeepItem) string {
	switch it.Act {
	case "windowsold", "hibernate", "restore", "windowsupdate":
		return "sistema"
	case "recycle":
		return "conferir"
	}
	if it.Risky != "" {
		return "sistema"
	}
	if it.Safe {
		return "seguro"
	}
	return "conferir"
}

// categoryTotals soma bytes por risco; usado nos testes e na estimativa.
func categoryTotals(items []DeepItem) map[string]int64 {
	tot := map[string]int64{"seguro": 0, "conferir": 0, "sistema": 0}
	for _, it := range items {
		tot[classifyRisk(it)] += it.Size
	}
	return tot
}

// selectedEstimate soma so o que esta marcado (indices escolhidos).
func selectedEstimate(items []DeepItem, chosen map[int]bool) int64 {
	var total int64
	for i, it := range items {
		if chosen[i] {
			total += it.Size
		}
	}
	return total
}

type dryRow struct {
	Name  string `json:"name"`
	Size  string `json:"size"`
	Bytes int64  `json:"bytes"`
	Risk  string `json:"risk"`
	Paths int    `json:"paths"`
}

// dryRunRows resolve os ids marcados SEM apagar nada e sem consumir os ids:
// e a simulacao que mostra exatamente o que o botao de apagar faria.
func dryRunRows(ids []string) ([]dryRow, int64) {
	appMu.Lock()
	defer appMu.Unlock()
	var rows []dryRow
	var total int64
	for _, id := range ids {
		if act, ok := appActs[id]; ok {
			rows = append(rows, dryRow{act.Name, fmtSize(act.Size), act.Size, classifyRisk(act), len(act.Paths)})
			total += act.Size
			continue
		}
		if rec, ok := appPaths[id]; ok {
			rows = append(rows, dryRow{strings.Join(rec.Paths, ", "), fmtSize(rec.Size), rec.Size, "conferir", len(rec.Paths)})
			total += rec.Size
			continue
		}
		if it, ok := appItems[id]; ok {
			risk := "conferir"
			if it.Uninst != "" {
				risk = "conferir"
			}
			rows = append(rows, dryRow{it.Name, fmtSize(it.Size), it.Size, risk, 1})
			total += it.Size
		}
	}
	return rows, total
}

// scanRecentGrowth: pastas de dados (AppData/ProgramData) grandes E mexidas
// nos ultimos 14 dias -- e quem esta comendo o SSD agora, nao coisa antiga.
// So lista; nada aqui e apagavel direto (a limpeza e pelos cards de cache).
func scanRecentGrowth() []map[string]any {
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	progData := os.Getenv("ProgramData")
	if progData == "" {
		progData = `C:\ProgramData`
	}
	cutoff := time.Now().Add(-14 * 24 * time.Hour)
	type G struct {
		Path string
		Size int64
		Mod  time.Time
	}
	var found []G
	for _, base := range []string{local, roam, progData} {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(base, e.Name())
			sz, _ := dirSize(p)
			if sz < 200*1024*1024 {
				continue
			}
			// ultima modificacao real: arquivo mais novo dentro da pasta
			var newest time.Time
			filepath.WalkDir(p, func(_ string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if info, e2 := d.Info(); e2 == nil && info.ModTime().After(newest) {
						newest = info.ModTime()
					}
				}
				return nil
			})
			if newest.After(cutoff) {
				found = append(found, G{p, sz, newest})
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Size > found[j].Size })
	out := []map[string]any{}
	for i, g := range found {
		if i >= 15 {
			break
		}
		out = append(out, map[string]any{"path": g.Path, "size": fmtSize(g.Size),
			"when": g.Mod.Format("02/01/2006")})
	}
	return out
}

func registerV8(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/dryrun", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		var body struct {
			IDs []string `json:"ids"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		rows, total := dryRunRows(body.IDs)
		json.NewEncoder(w).Encode(map[string]any{"rows": rows, "total": fmtSize(total),
			"note": fmt.Sprintf("Simulacao: nada foi apagado. %d item(ns), ate %s se tudo sair.", len(rows), fmtSize(total))})
	}))
	mux.HandleFunc("/api/growth", auth(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"rows": scanRecentGrowth()})
	}))
}
