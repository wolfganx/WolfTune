package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
)

// Interface grafica local: abre no navegador, so neste PC (127.0.0.1), com senha aleatoria na URL.
func gui() {
	b := make([]byte, 16)
	rand.Read(b)
	token := hex.EncodeToString(b)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println("Nao consegui abrir a interface:", err)
		return
	}
	url := fmt.Sprintf("http://%s/?t=%s", ln.Addr().String(), token)
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("t") != token {
				http.Error(w, "sem acesso", 403)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/", auth(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, strings.ReplaceAll(guiHTML, "__TOKEN__", token))
	}))
	mux.HandleFunc("/api/status", auth(func(w http.ResponseWriter, r *http.Request) {
		free, total := freeSpace("C:")
		json.NewEncoder(w).Encode(map[string]any{
			"free": fmtSize(int64(free)), "total": fmtSize(int64(total)), "admin": isAdmin(),
		})
	}))
	mux.HandleFunc("/api/scan", auth(func(w http.ResponseWriter, r *http.Request) {
		items := categories()
		byCat := map[string]int64{}
		var total int64
		for _, it := range items {
			byCat[it.Cat] += it.Size
			total += it.Size
		}
		rows := []map[string]any{}
		for c, s := range byCat {
			rows = append(rows, map[string]any{"cat": c, "size": fmtSize(s)})
		}
		json.NewEncoder(w).Encode(map[string]any{"rows": rows, "total": fmtSize(total), "files": len(items)})
	}))
	mux.HandleFunc("/api/clean", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		items := categories()
		var freed int64
		ok := 0
		for _, it := range items {
			if err := removeFile(it.Path); err == nil {
				ok++
				freed += it.Size
			}
		}
		logReport(fmt.Sprintf("GUI: %d temporarios apagados, %s liberados", ok, fmtSize(freed)))
		json.NewEncoder(w).Encode(map[string]any{"ok": ok, "freed": fmtSize(freed)})
	}))
	mux.HandleFunc("/api/trim", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		out, err := exec.Command("defrag", "C:", "/O").CombinedOutput()
		msg := string(out)
		if err != nil {
			msg += "\nErro: " + err.Error() + " (precisa Administrador)"
		}
		json.NewEncoder(w).Encode(map[string]any{"out": msg})
	}))
	fmt.Println("\nInterface grafica aberta no navegador:")
	fmt.Println(url)
	fmt.Println("Feche esta janela do programa para encerrar a interface.")
	if runtime.GOOS == "windows" {
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
	http.Serve(ln, mux)
}

const guiHTML = `<!doctype html><html lang="pt-BR"><head><meta charset="utf-8">
<title>WolfTune (legado)</title><style>
body{font-family:Segoe UI,Arial,sans-serif;background:#111;color:#eee;max-width:720px;margin:40px auto;padding:0 16px}
button{background:#2563eb;color:#fff;border:0;padding:12px 20px;border-radius:8px;font-size:16px;cursor:pointer;margin:6px 6px 6px 0}
button.danger{background:#dc2626} pre{background:#1c1c1c;padding:14px;border-radius:8px;white-space:pre-wrap}
.card{background:#1a1a1a;border:1px solid #333;border-radius:12px;padding:20px;margin:16px 0}
</style></head><body>
<h1>🐺 WolfTune (interface legada)</h1>
<div class="card"><b>Espaço livre (C:):</b> <span id="status">carregando...</span></div>
<div class="card"><h3>Temporários e cache antigos</h3>
<button onclick="scan()">Analisar</button>
<button class="danger" onclick="clean()">Limpar agora</button>
<pre id="out">Clique em Analisar para ver quanto pode liberar.</pre></div>
<div class="card"><h3>Otimizar SSD (TRIM)</h3>
<button onclick="trim()">Otimizar</button><pre id="trimout"></pre></div>
<p style="color:#999">Limpeza profunda, duplicados e WinSxS ficam no menu do programa (opções 4 a 6), com confirmações extras.</p>
<script>
const t="__TOKEN__";
async function status(){let r=await fetch("/api/status?t="+t);let j=await r.json();
document.getElementById("status").textContent=j.free+" livres de "+j.total+(j.admin?" (Administrador)":" (sem Administrador)");}
async function scan(){let r=await fetch("/api/scan?t="+t);let j=await r.json();
let s=j.rows.map(x=>x.cat+": "+x.size).join("\n")+"\n\nTOTAL: "+j.total+" em "+j.files+" arquivos";
document.getElementById("out").textContent=s||"Nada para limpar.";}
async function clean(){if(!confirm("Apagar temporários/cache com mais de 7 dias?"))return;
let r=await fetch("/api/clean?t="+t,{method:"POST"});let j=await r.json();
document.getElementById("out").textContent=j.ok+" arquivos apagados, "+j.freed+" liberados.";status();}
async function trim(){document.getElementById("trimout").textContent="Otimizando...";
let r=await fetch("/api/trim?t="+t,{method:"POST"});let j=await r.json();
document.getElementById("trimout").textContent=j.out;}
status();
</script></body></html>`
