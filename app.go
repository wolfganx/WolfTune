package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// App grafico (sem CMD): servidor interno so neste PC, com senha na URL,
// exibido na janela propria do WolfTune (WebView2). Sem WebView2, cai
// pra reserva: abre no navegador, como antes, avisando o usuario.
// O identificador roda sozinho ao abrir: maiores pastas + coisas nao usadas.
// Nada e apagado sem marcar e clicar em "Apagar permanentemente" + confirmar.
var (
	appMu    sync.Mutex
	appItems = map[string]Unused{} // id -> item autorizado nesta sessao
	appSeq   int
)

func registerItem(u Unused) string {
	appMu.Lock()
	defer appMu.Unlock()
	appSeq++
	id := strconv.Itoa(appSeq)
	appItems[id] = u
	return id
}

func scanUnused() []Unused {
	home, _ := os.UserHomeDir()
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	var items []Unused
	seen := map[string]bool{}
	add := func(u Unused) {
		k := strings.ToLower(u.Path + u.Name)
		if !seen[k] && u.Size > 0 {
			seen[k] = true
			items = append(items, u)
		}
	}
	now := time.Now()
	for _, sub := range []string{"Downloads", "Desktop", "Documents", "Videos", "Pictures"} {
		filepath.WalkDir(filepath.Join(home, sub), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, e := d.Info()
			if e != nil {
				return nil
			}
			days := int(now.Sub(info.ModTime()).Hours() / 24)
			ext := strings.ToLower(filepath.Ext(d.Name()))
			isInstaller := map[string]bool{".exe": true, ".msi": true, ".zip": true, ".rar": true, ".7z": true, ".iso": true}[ext]
			if info.Size() >= 200*1024*1024 && days >= 180 {
				add(Unused{d.Name(), fmt.Sprintf("Arquivo grande em %s, sem mexer ha %d dias", sub, days), p, info.Size(), ""})
			} else if sub == "Downloads" && isInstaller && info.Size() >= 50*1024*1024 && days >= 90 {
				add(Unused{d.Name(), fmt.Sprintf("Instalador/compactado em Downloads ha %d dias", days), p, info.Size(), ""})
			}
			return nil
		})
	}
	skip := map[string]bool{"microsoft": true, "windows": true, "packages": true, "temp": true,
		"google": true, "bravesoftware": true, "mozilla": true}
	for _, base := range []string{local, roam, `C:\ProgramData`} {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || skip[strings.ToLower(e.Name())] {
				continue
			}
			p := filepath.Join(base, e.Name())
			info, err := e.Info()
			if err != nil {
				continue
			}
			days := int(now.Sub(info.ModTime()).Hours() / 24)
			if days < 180 {
				continue
			}
			if sz, _ := dirSize(p); sz >= 300*1024*1024 {
				add(Unused{e.Name(), fmt.Sprintf("Pasta de dados sem mexer ha %d dias", days), p, sz, ""})
			}
		}
	}
	// restos conhecidos (Naughty Dog, instaladores de driver, caches)
	progData := os.Getenv("ProgramData")
	if progData == "" {
		progData = `C:\ProgramData`
	}
	for _, c := range []struct{ name, desc, path string }{
		{"Cache Naughty Dog (The Last of Us)", "Cache/shader do jogo", filepath.Join(progData, "Naughty Dog")},
		{"Instalador AMD antigo", "Resto de driver AMD", `C:\AMD`},
		{"Instalador NVIDIA antigo", "Resto de driver NVIDIA", `C:\NVIDIA`},
		{"Instalador Intel antigo", "Resto de driver Intel", `C:\Intel`},
		{"Cache de shaders DirectX", "Recria sozinho", filepath.Join(local, "D3DSCache")},
		{"Relatorios de erro", "CrashDumps", filepath.Join(local, "CrashDumps")},
	} {
		if _, err := os.Stat(c.path); err == nil {
			if sz, _ := dirSize(c.path); sz > 0 {
				add(Unused{c.name, c.desc, c.path, sz, ""})
			}
		}
	}
	for _, pr := range oldPrograms() {
		add(pr)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Size > items[j].Size })
	if len(items) > 40 {
		items = items[:40]
	}
	return items
}

func scanLargest() []map[string]any {
	root := `C:\`
	sizes := map[string]int64{}
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return nil
		}
		dir := filepath.Dir(p)
		for {
			rel, err := filepath.Rel(root, dir)
			if err != nil || rel == "." {
				break
			}
			if strings.Count(rel, `\`)+1 <= 4 {
				sizes[dir] += info.Size()
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
		return nil
	})
	type F struct {
		Path string
		Size int64
	}
	var folders []F
	for p, s := range sizes {
		if s >= 300*1024*1024 {
			folders = append(folders, F{p, s})
		}
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].Size > folders[j].Size })
	var out []map[string]any
	for i, f := range folders {
		if i >= 25 {
			break
		}
		rel, _ := filepath.Rel(root, f.Path)
		out = append(out, map[string]any{"path": f.Path, "size": fmtSize(f.Size), "depth": strings.Count(rel, `\`)})
	}
	return out
}

func guiApp() {
	// Instancia unica: se ja tem um WolfTune aberto, traz a janela dele
	// pra frente e fecha esta, em vez de subir dois servidores brigando.
	if action, release := acquireSingleInstance(); action == instanceFocus {
		release()
		if !focusExistingWindow() {
			// Sem janela pra focar (reserva do navegador): avisa em
			// vez de subir um segundo servidor brigando com o primeiro.
			notifyAlreadyOpen()
		}
		return
	} else {
		defer release()
	}
	b := make([]byte, 16)
	rand.Read(b)
	token := hex.EncodeToString(b)
	ln, localHost, err := listenLocal()
	if err != nil {
		logReport("App: erro ao abrir interface: " + err.Error())
		return
	}
	url := fmt.Sprintf("http://%s/?t=%s", localHost, token)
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
		fmt.Fprint(w, strings.ReplaceAll(appHTML, "__TOKEN__", token))
	}))
	mux.HandleFunc("/api/status", auth(func(w http.ResponseWriter, r *http.Request) {
		free, total := freeSpace("C:")
		json.NewEncoder(w).Encode(map[string]any{"free": fmtSize(int64(free)), "total": fmtSize(int64(total)), "admin": isAdmin()})
	}))
	mux.HandleFunc("/api/unused", auth(func(w http.ResponseWriter, r *http.Request) {
		items := scanUnused()
		rows := []map[string]any{}
		var total int64
		for _, it := range items {
			total += it.Size
			rows = append(rows, map[string]any{
				"id": registerItem(it), "name": it.Name, "reason": it.Reason,
				"path": it.Path, "size": fmtSize(it.Size), "bytes": it.Size,
				"program": it.Uninst != "",
			})
		}
		json.NewEncoder(w).Encode(map[string]any{"rows": rows, "total": fmtSize(total)})
	}))
	mux.HandleFunc("/api/largest", auth(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"rows": scanLargest()})
	}))
	mux.HandleFunc("/api/delete", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		var body struct {
			IDs []string `json:"ids"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		freeBefore, _ := freeSpace("C:")
		var freed int64
		var done, failed []string
		for _, id := range body.IDs {
			if strings.HasPrefix(id, "p") {
				appMu.Lock()
				rec, ok := appPaths[id]
				if ok {
					delete(appPaths, id)
				}
				act, hasAct := appActs[id]
				if hasAct {
					delete(appActs, id)
				}
				appMu.Unlock()
				if !ok && !hasAct {
					continue
				}
				if hasAct {
					switch act.Act {
					case "hibernate":
						if err := exec.Command("powercfg", "/hibernate", "off").Run(); err != nil {
							failed = append(failed, act.Name)
						} else {
							freed += act.Size
							done = append(done, act.Name)
						}
					case "restore":
						if err := exec.Command("vssadmin", "delete", "shadows", "/for=C:", "/oldest", "/quiet").Run(); err != nil {
							failed = append(failed, act.Name)
						} else {
							done = append(done, act.Name)
						}
					case "windowsold":
						exec.Command("takeown", "/F", act.Paths[0], "/R", "/D", "Y").Run()
						exec.Command("icacls", act.Paths[0], "/grant", "administrators:F", "/T", "/Q").Run()
						f, _, fl := deleteContents(act.Paths)
						f2, _, fl2 := forceRemovePath(act.Paths[0])
						freed += f + f2
						if rem := remainingSize(act.Paths); rem > 0 {
							failed = append(failed, fmt.Sprintf("%s (restou %s, %d falhas; abra como Administrador)", act.Name, fmtSize(rem), fl+fl2))
						} else {
							done = append(done, act.Name)
						}
					case "recycle":
						exec.Command("powershell", "-NoProfile", "-Command", "Clear-RecycleBin -Force -ErrorAction SilentlyContinue").Run()
						f, _, fl := deleteContents(act.Paths)
						freed += f
						if rem := remainingSize(act.Paths); rem > 0 && f == 0 {
							failed = append(failed, fmt.Sprintf("%s (restou %s, %d falhas)", act.Name, fmtSize(rem), fl))
						} else if rem > 0 {
							done = append(done, fmt.Sprintf("%s (restou %s em uso)", act.Name, fmtSize(rem)))
						} else {
							done = append(done, act.Name)
						}
					case "windowsupdate":
						if isAdmin() {
							exec.Command("net", "stop", "wuauserv").Run()
							exec.Command("net", "stop", "bits").Run()
						}
						f, _, fl := deleteContents(act.Paths)
						if isAdmin() {
							exec.Command("net", "start", "bits").Run()
							exec.Command("net", "start", "wuauserv").Run()
						}
						freed += f
						if rem := remainingSize(act.Paths); rem > 0 && f == 0 {
							failed = append(failed, fmt.Sprintf("%s (restou %s, %d falhas; abra como Administrador)", act.Name, fmtSize(rem), fl))
						} else if rem > 0 {
							done = append(done, fmt.Sprintf("%s (restou %s em uso)", act.Name, fmtSize(rem)))
						} else {
							done = append(done, act.Name)
						}
					default:
						f, _, fl := deleteContents(act.Paths)
						freed += f
						if rem := remainingSize(act.Paths); rem > 0 && f == 0 {
							failed = append(failed, fmt.Sprintf("%s (restou %s, %d falhas; feche o jogo/navegador e abra como Administrador)", act.Name, fmtSize(rem), fl))
						} else if rem > 0 {
							done = append(done, fmt.Sprintf("%s (restou %s em uso/sem permissao)", act.Name, fmtSize(rem)))
						} else {
							done = append(done, act.Name)
						}
					}
					logReport("App: limpeza profunda: " + act.Name)
					continue
				}
				for _, path := range rec.Paths {
					f, _, _ := forceRemovePath(path)
					freed += f
					if _, err := os.Lstat(path); err == nil {
						failed = append(failed, path+" (restou "+fmtSize(remainingSize([]string{path}))+")")
					} else {
						done = append(done, path)
						logReport("App: apagado permanentemente: " + path)
					}
				}
				continue
			}
			appMu.Lock()
			it, ok := appItems[id]
			if ok {
				delete(appItems, id) // cada item so pode ser apagado uma vez
			}
			appMu.Unlock()
			if !ok {
				continue
			}
			if it.Uninst != "" {
				exec.Command("cmd", "/C", it.Uninst).Start()
				done = append(done, it.Name+" (desinstalador aberto)")
				logReport("App: desinstalacao iniciada: " + it.Name)
				continue
			}
			f, _, _ := forceRemovePath(it.Path)
			freed += f
			if _, err := os.Lstat(it.Path); err == nil {
				failed = append(failed, it.Name+" (restou "+fmtSize(remainingSize([]string{it.Path}))+"; feche o programa e abra como Administrador)")
			} else {
				done = append(done, it.Name)
				logReport("App: apagado permanentemente: " + it.Path + " (" + fmtSize(f) + ")")
			}
		}
		freeAfter, _ := freeSpace("C:")
		recordEvent("Limpeza", "Apagar permanentemente", fmt.Sprintf("liberado %s; livre %s -> %s; %d removidos, %d com resto/falha", fmtSize(freed), fmtSize(int64(freeBefore)), fmtSize(int64(freeAfter)), len(done), len(failed)))
		json.NewEncoder(w).Encode(map[string]any{"freed": fmtSize(freed), "done": done, "failed": failed,
			"freeBefore": fmtSize(int64(freeBefore)), "freeAfter": fmtSize(int64(freeAfter))})
	}))
	mux.HandleFunc("/api/temp", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		items := categories()
		var freed int64
		ok := 0
		for _, it := range items {
			if err := removeOne(it.Path); err == nil {
				ok++
				freed += it.Size
			}
		}
		logReport(fmt.Sprintf("App: temporarios %d arquivos, %s", ok, fmtSize(freed)))
		recordEvent("Limpeza", "Temporários e cache", fmt.Sprintf("%d arquivos, %s liberados", ok, fmtSize(freed)))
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
			msg += "\nErro: " + err.Error() + " (abra o app como Administrador)"
		}
		json.NewEncoder(w).Encode(map[string]any{"out": msg})
	}))

	mux.HandleFunc("/api/deep", auth(func(w http.ResponseWriter, r *http.Request) {
		rows := []map[string]any{}
		for _, it := range deepItems() {
			id := registerAct(it)
			rows = append(rows, map[string]any{"id": id, "name": it.Name, "desc": it.Desc,
				"size": fmtSize(it.Size), "bytes": it.Size, "risky": it.Risky != "", "safe": it.Safe,
				"risk": classifyRisk(it), "files": it.Files})
		}
		json.NewEncoder(w).Encode(map[string]any{"rows": rows})
	}))
	mux.HandleFunc("/api/bigold", auth(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"rows": scanBigOld()})
	}))
	mux.HandleFunc("/api/dup", auth(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"rows": scanDuplicates()})
	}))
	mux.HandleFunc("/api/programs", auth(func(w http.ResponseWriter, r *http.Request) {
		ps := "Get-ItemProperty HKLM:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*,HKLM:\\Software\\WOW6432Node\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*,HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\* -ErrorAction SilentlyContinue | Where-Object DisplayName | Sort-Object EstimatedSize -Descending | Select-Object -First 30 @{n='Programa';e={$_.DisplayName}}, @{n='MB';e={[math]::Round($_.EstimatedSize/1024)}}, InstallDate | Format-Table -AutoSize | Out-String -Width 200"
		out, _ := exec.Command("powershell", "-NoProfile", "-Command", ps).Output()
		json.NewEncoder(w).Encode(map[string]any{"out": string(out)})
	}))
	mux.HandleFunc("/api/health", auth(func(w http.ResponseWriter, r *http.Request) {
		ps := "Get-PhysicalDisk | ForEach-Object { $d=$_; $r=$d | Get-StorageReliabilityCounter -ErrorAction SilentlyContinue; [PSCustomObject]@{Disco=$d.FriendlyName; Tipo=$d.MediaType; Saude=$d.HealthStatus; TamanhoGB=[math]::Round($d.Size/1GB); Temperatura=$r.Temperature; Desgaste=$r.Wear; HorasLigado=$r.PowerOnHours} } | Format-List | Out-String -Width 200"
		out, err := exec.Command("powershell", "-NoProfile", "-Command", ps).Output()
		msg := string(out)
		if err != nil {
			msg += "\nErro: " + err.Error()
		}
		json.NewEncoder(w).Encode(map[string]any{"out": msg})
	}))
	mux.HandleFunc("/api/winsxs", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		action := r.URL.Query().Get("action")
		arg := "/AnalyzeComponentStore"
		if action == "clean" {
			arg = "/StartComponentCleanup"
		}
		out, err := exec.Command("DISM", "/Online", "/Cleanup-Image", arg).CombinedOutput()
		msg := string(out)
		if err != nil {
			msg += "\nErro: " + err.Error() + " (precisa Administrador)"
		}
		if action == "clean" {
			logReport("App: WinSxS limpo")
			recordEvent("Limpeza", "WinSxS (DISM)", "limpeza de componentes executada")
		}
		json.NewEncoder(w).Encode(map[string]any{"out": msg})
	}))
	mux.HandleFunc("/api/schedule", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		exe, _ := os.Executable()
		var out []byte
		var err error
		if r.URL.Query().Get("action") == "off" {
			out, err = exec.Command("schtasks", "/Delete", "/TN", "WolfTune", "/F").CombinedOutput()
		} else {
			out, err = exec.Command("schtasks", "/Create", "/TN", "WolfTune", "/TR",
				fmt.Sprintf(`"%s" /auto`, exe), "/SC", "MONTHLY", "/D", "1", "/ST", "10:00", "/RL", "HIGHEST", "/F").CombinedOutput()
		}
		msg := string(out)
		if err != nil {
			msg += "\nErro: " + err.Error() + " (precisa Administrador)"
		}
		json.NewEncoder(w).Encode(map[string]any{"out": msg})
	}))
	mux.HandleFunc("/api/quit", auth(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
		if f, ok := w.(http.Flusher); ok {
			f.Flush() // resposta sai antes de encerrar o processo
		}
		go func() {
			time.Sleep(150 * time.Millisecond)
			logReport("App fechado pelo usuario")
			os.Exit(0)
		}()
	}))
	registerV8(mux, auth)
	registerWolfTune(mux, auth)
	logReport("WolfTune aberto")
	recordEvent("WolfTune", "Programa aberto", map[bool]string{true: "como administrador", false: "sem administrador"}[isAdmin()])

	srv := &http.Server{Handler: mux}
	forceBrowser := os.Getenv("WOLFTUNE_NAVEGADOR") == "1"
	if decideDisplay(runtime.GOOS, webview2Available(), forceBrowser) == displayWindow {
		go srv.Serve(ln)
		if runWindow(url, localHost) {
			// Janela fechada: encerra o servidor interno junto,
			// sem processo fantasma.
			srv.Close()
			logReport("WolfTune fechado (janela)")
			return
		}
		// A janela nao abriu apesar do runtime presente: avisa e
		// cai pra reserva abaixo, com o servidor ja no ar.
		notifyFallback()
		openInBrowser(url)
		select {}
	}
	// Reserva: navegador padrao (Windows sem WebView2) ou terminal (Linux).
	if runtime.GOOS == "windows" && !forceBrowser {
		notifyFallback()
	}
	openInBrowser(url)
	http.Serve(ln, mux)
}

// openInBrowser abre a interface no navegador padrao; fora do Windows
// (testes/smoke em Linux) so imprime o endereco.
func openInBrowser(url string) {
	if runtime.GOOS == "windows" {
		exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	} else {
		fmt.Println(url)
	}
}

const appHTML = `<!doctype html><html lang="pt-BR"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>WolfTune — wolfganx_</title><style>
*{box-sizing:border-box}body{font-family:Segoe UI,Arial,sans-serif;background:#0f1115;color:#eee;max-width:860px;margin:0 auto;padding:24px 16px 60px}
h1{font-size:28px;margin:8px 0}.sub{color:#9aa3b2}
.card{background:#171a21;border:1px solid #262b36;border-radius:14px;padding:18px;margin:16px 0}
button{background:#2563eb;color:#fff;border:0;padding:12px 20px;border-radius:9px;font-size:15px;cursor:pointer;margin:4px 6px 4px 0}
button.danger{background:#dc2626;font-weight:600}button.ghost{background:#262b36}
.item{display:flex;gap:12px;align-items:flex-start;padding:12px 0;border-bottom:1px solid #232833}
.item:last-child{border-bottom:0}.item input{width:20px;height:20px;margin-top:2px}
.name{font-weight:600}.reason{color:#9aa3b2;font-size:13px}.path{color:#6b7280;font-size:12px;word-break:break-all}
.size{margin-left:auto;font-weight:700;white-space:nowrap}.tag{background:#7c2d12;color:#fdba74;font-size:11px;padding:2px 7px;border-radius:99px}
pre{background:#101318;padding:12px;border-radius:9px;white-space:pre-wrap;font-size:13px}
.cats{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin:18px 0}.cat{background:#171a21;border:1px solid #262b36;border-radius:14px;padding:16px;cursor:pointer;text-align:left;color:#eee;width:100%}.cat:hover{border-color:#2563eb}.cat .ico{font-size:26px}.cat .t{font-weight:700;font-size:17px;margin:6px 0 4px}.cat .d{color:#9aa3b2;font-size:13px;line-height:1.45}.cat.on{border-color:#2563eb;background:#1b2233}.lvl-ok{color:#4ade80;font-weight:700}.lvl-conf{color:#fbbf24;font-weight:700}.lvl-est{color:#f87171;font-weight:700}.find{padding:10px 0;border-bottom:1px solid #232833}.find:last-child{border-bottom:0}section{display:none}section.on{display:block}.row{display:flex;justify-content:space-between;padding:5px 0;border-bottom:1px solid #1f242e;font-size:14px}
</style></head><body>
<h1>🐺 WolfTune</h1>
<div class="sub">Limpeza, varredura e otimização do PC — sem apagar nada sem você marcar. <b>wolfganx_</b></div>
<div class="sub" id="status">Carregando...</div>
<div class="cats" id="cats">
<button class="cat" data-cat="limpeza" onclick="showCat('limpeza')"><div class="ico">🧹</div><div class="t">Limpeza</div><div class="d">Libera espaço do SSD: cache, temporários, duplicados. <b>Não</b> apaga nada sem você marcar e confirmar.</div></button>
<button class="cat" data-cat="varredura" onclick="showCat('varredura')"><div class="ico">🛡️</div><div class="t">Varredura</div><div class="d">Procura entradas suspeitas no PC e aparelhos estranhos na rede. Remover é guiado: <b>nada vem marcado</b> e sempre pede confirmação.</div></button>
<button class="cat" data-cat="otimizacao" onclick="showCat('otimizacao')"><div class="ico">⚡</div><div class="t">Otimização</div><div class="d">Desliga o que pesa sem fazer falta, com botão de desfazer. <b>Não</b> desativa antivírus nem serviço essencial.</div></button>
<button class="cat" data-cat="saude" onclick="showCat('saude')"><div class="ico">❤️</div><div class="t">Saúde do PC</div><div class="d">Espaço do SSD, saúde do disco, RAM, CPU e tempo ligado. <b>Não</b> muda nada — só lê.</div></button>
<button class="cat" data-cat="relatorio" onclick="showCat('relatorio')"><div class="ico">📋</div><div class="t">Relatório</div><div class="d">Tudo que foi feito nesta sessão, com os comandos executados. <b>Não</b> envia nada pra internet.</div></button>
<button class="cat" data-cat="transparencia" onclick="showCat('transparencia')"><div class="ico">🔎</div><div class="t">Segurança e transparência</div><div class="d">O que o WolfTune faz, o que ele <b>nunca</b> faz, e por que o Windows mostra aviso ao abrir.</div></button>
</div>
<div class="card" id="adminwarn" style="display:none;border-color:#7c2d12">
<h3>⚠️ Sem administrador</h3>
<p class="sub">O WolfTune pede administrador porque limpar cache do Windows, otimizar o SSD (TRIM), criar ponto de restauração e ver todos os processos exigem essa permissão. Sem ela, parte das funções fica limitada. Feche e abra de novo aceitando o aviso do Windows, ou clique com botão direito no WolfTune.exe → <b>Executar como administrador</b>.</p>
</div>
<section id="cat-limpeza">

<div class="card">
<h3>🚀 Liberar espaço agora (v8)</h3>
<p class="sub">Itens <b>seguros</b> (cache/temp que recria sozinho) já vêm marcados. <b>Conferir</b> e <b>sistema</b> vêm desmarcados — leia a descrição antes de marcar. Senhas e histórico dos navegadores ficam.</p>
<p><b>Selecionado:</b> <span id="deepsel">0 B</span> <span class="sub" id="deepcats"></span></p>
<button class="ghost" onclick="loadDeep()">Analisar de novo</button>
<button class="ghost" onclick="markSafe()">Marcar só os seguros</button>
<button class="ghost" onclick="markNone()">Desmarcar tudo</button>
<button class="ghost" onclick="dryRun()">Simular (não apaga nada)</button>
<div id="deep">Analisando caches e temporários...</div>
<button class="danger" onclick="delDeep()">Apagar permanentemente</button>
<button class="ghost" id="cancelbtn" style="display:none" onclick="cancelDel()">Cancelar</button>
<div id="progwrap" style="display:none;background:#262b36;border-radius:99px;height:14px;margin:10px 0"><div id="prog" style="background:#dc2626;height:14px;border-radius:99px;width:0%"></div></div>
<pre id="deepout" style="display:none"></pre>
</div>

<div class="card">
<h3>🔎 Identificador de coisas não usadas</h3>
<p class="sub">Só coisas <b>antigas</b> (180+ dias sem uso) e programas esquecidos. O espaço recente está no card de cima.</p>
<div id="unused">Analisando teu PC... pode levar um minuto.</div>
<p><b>Total identificado:</b> <span id="total">-</span> &nbsp; <b>Selecionado:</b> <span id="sel">0 B</span></p>
<button class="danger" onclick="del()">Apagar permanentemente</button>
<button class="ghost" onclick="loadUnused()">Analisar de novo</button>
<pre id="delout" style="display:none"></pre>
</div>

<div class="card">
<h3>📈 Quem está crescendo (últimos 14 dias)</h3>
<p class="sub">Pastas de dados grandes e mexidas recentemente — é quem está comendo o SSD agora. Só lista: a limpeza é pelos cards de cache acima.</p>
<button class="ghost" onclick="loadGrowth()">Analisar crescimento</button>
<div id="growth"></div>
</div>

<div class="card">
<h3>📁 Maiores pastas do disco</h3>
<div id="largest">Analisando...</div>
</div>


<div class="card">
<h3>👯 Arquivos duplicados grandes</h3>
<p class="sub">Cópias idênticas acima de 100 MB. A primeira cópia fica, as outras saem.</p>
<button class="ghost" onclick="loadDup()">Procurar duplicados</button>
<div id="dup"></div>
<button class="danger" onclick="delDup()">Apagar permanentemente</button>
</div>

<div class="card">
<h3>🐘 Arquivos grandes e antigos</h3>
<p class="sub">Mais de 500 MB sem mexer há 180+ dias. Só lista, pra você decidir.</p>
<button class="ghost" onclick="loadBig()">Listar</button>
<div id="bigold"></div>
</div>

<div class="card">
<h3>🪟 WinSxS (componentes do Windows Update)</h3>
<button class="ghost" onclick="winsxs('analyze')">Analisar</button>
<button onclick="winsxs('clean')">Limpar WinSxS</button>
<pre id="winsxsout" style="display:none"></pre>
</div>

<div class="card">
<h3>📦 Programas instalados por tamanho</h3>
<button class="ghost" onclick="programs()">Ver programas</button>
<pre id="progout" style="display:none"></pre>
</div>

<div class="card">
<h3>❤️ Saúde do SSD</h3>
<button class="ghost" onclick="health()">Ver saúde</button>
<pre id="healthout" style="display:none"></pre>
</div>

<div class="card">
<h3>📅 Limpeza automática mensal</h3>
<p class="sub">Todo dia 1, às 10h, limpa só temporários/cache antigos e grava no relatório.</p>
<button onclick="schedule('on')">Agendar</button>
<button class="ghost" onclick="schedule('off')">Remover agendamento</button>
<pre id="schedout" style="display:none"></pre>
</div>

<div class="card">
<h3>⚡ Limpeza rápida</h3>
<button onclick="temp()">Limpar temporários e cache</button>
<button onclick="trim()">Otimizar SSD (TRIM)</button>
<button class="ghost" onclick="quit()">Sair do app</button>
<pre id="quick" style="display:none"></pre>
</div>

</section>

<section id="cat-varredura">
<div class="card">
<h3>🛡️ Entradas suspeitas neste PC</h3>
<p class="sub">Olha conexões, portas abertas, processos em pastas estranhas, programas que iniciam sozinhos, serviços e contas. A varredura é só leitura. Depois, se quiser tirar algo suspeito da raiz, <b>marca a caixa do item</b> (nada vem marcado — muito programa sinalizado é conhecido e usado, tipo Discord e jogos no AppData) e revisa a confirmação antes de qualquer remoção.</p>
<button onclick="runScan('entradas')">Varrer este PC</button>
<div id="scan-entradas"></div>
</div>
<div class="card">
<h3>🌐 Aparelhos e conexões na rede</h3>
<p class="sub">Lista os aparelhos da sua rede local, quem está conectado a este PC, portas em escuta e acesso remoto ligado. Aparelho desconhecido pode ser celular, TV ou impressora da casa — aparelho dos outros não dá pra remover daqui, só orienta. Acesso remoto ligado dá pra desativar marcando a caixa, com desfazer.</p>
<button onclick="runScan('rede')">Varrer a rede</button>
<div id="scan-rede"></div>
</div>
<div class="card">
<h3>🧰 Itens removidos e quarentena</h3>
<p class="sub">Tudo que a remoção guiada tirou fica registrado aqui. Arquivo suspeito vai pra <b>quarentena</b> (nunca é apagado direto) e dá pra <b>restaurar</b>. Inicialização, serviço e acesso remoto têm <b>desfazer</b> com o estado anterior guardado. Processo encerrado não volta sozinho.</p>
<button class="ghost" onclick="loadRemovals()">Atualizar lista</button>
<div id="removals"><p class="sub">Clique em atualizar pra ver o que já foi removido.</p></div>
</div>
</section>

<section id="cat-otimizacao">
<div class="card">
<h3>⚡ Otimização segura e reversível</h3>
<p class="sub" id="optwin">Lendo o estado atual do Windows...</p>
<p class="sub">Antes da primeira mudança, o WolfTune cria um <b>ponto de restauração</b>. Cada item guarda o valor anterior exato e tem <b>Desfazer</b>. Nada de desativar antivírus, serviço essencial ou "limpar RAM".</p>
<button onclick="restorePoint()">Criar ponto de restauração agora</button>
<button class="ghost" onclick="loadOpt()">Atualizar estado</button>
<pre id="optout" style="display:none"></pre>
<div id="optitems"></div>
</div>
<div class="card">
<h3>🚀 Programas que iniciam com o Windows</h3>
<p class="sub">Quanto menos programa liga junto, mais rápido o PC fica pronto. Desligar aqui <b>não desinstala</b> — só impede de abrir sozinho, e dá pra religar quando quiser.</p>
<div id="startup">Carregando...</div>
</div>
</section>

<section id="cat-saude">
<div class="card">
<h3>❤️ Saúde do PC</h3>
<button onclick="loadHealth()">Atualizar</button>
<div id="healthpc">Carregando...</div>
</div>
<div class="card">
<h3>📁 Maiores pastas do disco</h3>
<p class="sub">Quem mais ocupa o SSD. A limpeza fica na categoria Limpeza.</p>
<button class="ghost" onclick="loadLargest2()">Analisar maiores pastas</button>
<div id="largest2"></div>
</div>
</section>

<section id="cat-relatorio">
<div class="card">
<h3>📋 Relatório desta sessão</h3>
<p class="sub">Limpezas com antes/depois, otimizações aplicadas e desfeitas, varreduras e os comandos PowerShell executados — tudo visível.</p>
<button onclick="loadReport()">Atualizar</button>
<button onclick="saveReport()">Salvar relatório (.txt)</button>
<div id="report"></div>
</div>
</section>

<section id="cat-transparencia">
<div class="card">
<h3>🔎 Segurança e transparência</h3>
<p><b>O que o WolfTune nunca faz:</b></p>
<div class="row"><span>Apagar sem você marcar e confirmar</span><b>nunca</b></div>
<div class="row"><span>Enviar seus dados pra internet</span><b>nunca</b></div>
<div class="row"><span>"Limpar RAM" (isso deixa o PC mais lento, não mais rápido)</span><b>nunca</b></div>
<div class="row"><span>Desativar antivírus ou serviço essencial do Windows</span><b>nunca</b></div>
<div class="row"><span>Mudar ajuste sem guardar o valor anterior pra desfazer</span><b>nunca</b></div>
<div class="row"><span>Remover item suspeito sem você marcar a caixa e confirmar</span><b>nunca</b></div>
<div class="row"><span>Apagar arquivo suspeito direto (vai pra quarentena, com restaurar)</span><b>nunca</b></div>
<div class="row"><span>Apagar conta de usuário ou aparelho da rede automaticamente</span><b>nunca</b></div>
<p class="sub" style="margin-top:14px"><b>Código aberto:</b> o código do WolfTune será publicado no GitHub, pra qualquer pessoa ler exatamente o que cada botão faz. Os comandos PowerShell que ele executa aparecem no Relatório desta sessão.</p>
<p class="sub"><b>Por que o Windows mostra "arquivo desconhecido"?</b> Porque o programa ainda não tem certificado de assinatura digital pago (custa algumas centenas de dólares por ano). Sem ele, o SmartScreen avisa em qualquer programa novo, mesmo sendo seguro. Pra abrir: <b>Mais informações → Executar assim mesmo</b>. Baixe sempre da página oficial do wolfganx_ — nunca de link mandado por comentário ou mensagem.</p>
<p class="sub"><b>Por que pede administrador?</b> Limpar cache do Windows, otimizar o SSD (TRIM), criar ponto de restauração e enxergar todos os processos exigem essa permissão. O WolfTune não usa isso pra nada além do que está nesta tela.</p>
<p class="sub"><b>Sem selo falso:</b> um selo desenhado no programa não prova nada — qualquer vírus pode desenhar um. A confiança aqui vem do código aberto, dos comandos visíveis e de nada ser apagado sem você marcar.</p>
</div>
</section>

<script>
const t="__TOKEN__";
function fmt(b){let u=["B","KB","MB","GB","TB"],i=0;while(b>=1024&&i<4){b/=1024;i++}return b.toFixed(2)+" "+u[i]}
async function status(){let j=await(await fetch("/api/status?t="+t)).json();
document.getElementById("status").textContent="C: "+j.free+" livres de "+j.total+(j.admin?" • Administrador":" • sem Administrador");
let aw=document.getElementById("adminwarn");if(aw)aw.style.display=j.admin?"none":"block";}
async function loadUnused(){
document.getElementById("unused").textContent="Analisando teu PC... pode levar um minuto.";
let j=await(await fetch("/api/unused?t="+t)).json();
document.getElementById("total").textContent=j.total;
if(!j.rows.length){document.getElementById("unused").textContent="Nada esquecido encontrado. PC enxuto! 🎉";return;}
document.getElementById("unused").innerHTML=j.rows.map(x=>
'<label class="item"><input type="checkbox" value="'+x.id+'" data-bytes="'+x.bytes+'" onchange="sel()">'+
'<span><span class="name">'+x.name+'</span> '+(x.program?'<span class="tag">programa: desinstala</span>':'')+
'<div class="reason">'+x.reason+'</div><div class="path">'+(x.path||"")+'</div></span>'+
'<span class="size">'+x.size+'</span></label>').join("");
sel();}
function sel(){let s=0;document.querySelectorAll("#unused input:checked").forEach(c=>s+=+c.dataset.bytes);
document.getElementById("sel").textContent=fmt(s);}
async function del(){
let ids=[...document.querySelectorAll("#unused input:checked")].map(c=>c.value);
if(!ids.length){alert("Marca pelo menos um item primeiro.");return;}
if(!confirm("Apagar permanentemente "+ids.length+" item(ns)?\nIsso nao vai pra lixeira e nao tem volta."))return;
let o=document.getElementById("delout");o.style.display="block";o.textContent="Apagando... nao feche o app.";
let j;try{j=await(await fetch("/api/delete?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({ids})})).json();}
catch(e){o.textContent="Erro ao apagar: "+e;return;}
o.textContent="Liberado: "+j.freed+"\nEspaco livre: "+j.freeBefore+" -> "+j.freeAfter+"\nRemovidos:\n"+(j.done||[]).join("\n")+
((j.failed&&j.failed.length)?"\nNao saiu tudo:\n"+j.failed.join("\n"):"");
status();loadUnused();}
async function loadLargest(){
let j=await(await fetch("/api/largest?t="+t)).json();
document.getElementById("largest").innerHTML=j.rows.map(x=>
'<div class="row"><span style="padding-left:'+(x.depth*18)+'px">'+x.path+'</span><b>'+x.size+'</b></div>').join("");}
async function temp(){let j=await(await fetch("/api/temp?t="+t,{method:"POST"})).json();
let o=document.getElementById("quick");o.style.display="block";
o.textContent=j.ok+" arquivos temporarios apagados, "+j.freed+" liberados.";status();}
async function trim(){let o=document.getElementById("quick");o.style.display="block";o.textContent="Otimizando...";
let j=await(await fetch("/api/trim?t="+t,{method:"POST"})).json();o.textContent=j.out;}

function checkItem(x,extra){return '<label class="item"><input type="checkbox" value="'+x.id+'" data-bytes="'+(x.bytes||0)+'" data-risk="'+(x.risk||'')+'"'+(x.safe?' checked':'')+' onchange="deepSel()">'+
'<span><span class="name">'+x.name+'</span>'+(x.risky?' <span class="tag">risco: leia a descrição</span>':'')+
'<div class="reason">'+(x.desc||x.reason||"")+'</div>'+(extra||"")+'</span>'+
'<span class="size">'+x.size+'</span></label>';}
const RISK={seguro:"✅ Seguro — recria sozinho",conferir:"⚠️ Conferir — pode fazer falta",sistema:"🪟 Sistema — leia antes de marcar"};
async function loadDeep(){document.getElementById("deep").textContent="Analisando...";
let j=await(await fetch("/api/deep?t="+t)).json();
if(!j.rows.length){document.getElementById("deep").textContent="Nada encontrado.";return;}
let html="";
for(let r of ["seguro","conferir","sistema"]){let g=j.rows.filter(x=>x.risk==r);if(!g.length)continue;
let tot=g.reduce((a,x)=>a+(x.bytes||0),0);
html+='<h4 style="margin:14px 0 2px">'+RISK[r]+' <span class="sub">('+fmt(tot)+' no total)</span></h4>'+g.map(x=>checkItem(x)).join("");}
document.getElementById("deep").innerHTML=html;deepSel();}
function markSafe(){document.querySelectorAll("#deep input").forEach(c=>c.checked=c.dataset.risk=="seguro");deepSel();}
function markNone(){document.querySelectorAll("#deep input").forEach(c=>c.checked=false);deepSel();}
async function dryRun(){let ids=[...document.querySelectorAll("#deep input:checked")].map(c=>c.value);
let o=document.getElementById("deepout");o.style.display="block";
if(!ids.length){o.textContent="Marca pelo menos um item pra simular.";return;}
let j=await(await fetch("/api/dryrun?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({ids})})).json();
o.textContent=j.note+"\n"+j.rows.map(x=>"- "+x.name+": "+x.size+" ("+x.risk+")").join("\n");}
async function loadGrowth(){document.getElementById("growth").textContent="Analisando...";
let j=await(await fetch("/api/growth?t="+t)).json();
document.getElementById("growth").innerHTML=j.rows.length?j.rows.map(x=>
'<div class="row"><span>'+x.path+'<div class="reason">mexido em: '+x.when+'</div></span><b>'+x.size+'</b></div>').join("")
:"Nenhuma pasta grande mexida nos últimos 14 dias.";}
let cancelFlag=false;function cancelDel(){cancelFlag=true;}
async function delChecked(sel,outId){
let ids=[...document.querySelectorAll(sel+" input:checked")].map(c=>c.value);
if(!ids.length){alert("Marca pelo menos um item primeiro.");return false;}
if(!confirm("Apagar permanentemente "+ids.length+" item(ns)?\nNao vai pra lixeira e nao tem volta."))return false;
let o=document.getElementById(outId);o.style.display="block";o.textContent="Apagando... nao feche a janela do WolfTune.";
let j;try{j=await(await fetch("/api/delete?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({ids})})).json();}
catch(e){o.textContent="Erro ao apagar: "+e;return false;}
o.textContent="Liberado: "+j.freed+"\nEspaco livre: "+j.freeBefore+" -> "+j.freeAfter+"\nRemovidos:\n"+(j.done||[]).join("\n")+
((j.failed&&j.failed.length)?"\nNao saiu tudo:\n"+j.failed.join("\n"):"");
status();return true;}
function deepSel(){let s=0,cats={};document.querySelectorAll("#deep input:checked").forEach(c=>{s+=+c.dataset.bytes;cats[c.dataset.risk]=(cats[c.dataset.risk]||0)+(+c.dataset.bytes);});
let e=document.getElementById("deepsel");if(e)e.textContent=fmt(s);
let ce=document.getElementById("deepcats");if(ce)ce.textContent=Object.keys(cats).length?"("+Object.entries(cats).map(([k,v])=>k+": "+fmt(v)).join(" · ")+")":"";}
async function delDeep(){
let boxes=[...document.querySelectorAll("#deep input:checked")];
if(!boxes.length){alert("Marca pelo menos um item primeiro.");return;}
let total=boxes.reduce((a,c)=>a+(+c.dataset.bytes),0);
if(!confirm("Apagar permanentemente "+boxes.length+" item(ns), ate "+fmt(total)+"?\nNao vai pra lixeira e nao tem volta."))return;
cancelFlag=false;
let o=document.getElementById("deepout");o.style.display="block";o.textContent="";
let pw=document.getElementById("progwrap"),pg=document.getElementById("prog"),cb=document.getElementById("cancelbtn");
pw.style.display="block";cb.style.display="inline-block";pg.style.width="0%";
let lines=[],doneBytes=0;
for(let i=0;i<boxes.length;i++){
if(cancelFlag){lines.push("Cancelado por voce em "+i+" de "+boxes.length+" itens. O resto ficou intacto.");break;}
let j;try{j=await(await fetch("/api/delete?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({ids:[boxes[i].value]})})).json();}
catch(e){lines.push("Erro de rede no item "+(i+1)+": "+e);break;}
lines.push("["+(i+1)+"/"+boxes.length+"] liberado "+j.freed+" | livre "+j.freeBefore+" -> "+j.freeAfter);
(j.done||[]).forEach(d=>lines.push("  OK: "+d));
(j.failed||[]).forEach(f=>lines.push("  FALHOU/RESTOU: "+f));
doneBytes+=+boxes[i].dataset.bytes;
pg.style.width=(total?Math.round(doneBytes/total*100):100)+"%";
o.textContent=lines.join("\n");}
cb.style.display="none";status();loadDeep();}
async function loadDup(){document.getElementById("dup").textContent="Procurando (confere o conteúdo, pode demorar)...";
let j=await(await fetch("/api/dup?t="+t)).json();
document.getElementById("dup").innerHTML=j.rows.length?j.rows.map(x=>
'<label class="item"><input type="checkbox" value="'+x.id+'"><span><span class="name">'+x.copies.length+' cópia(s) extra(s) de '+x.size+'</span>'+
'<div class="reason">Mantém: '+x.keep+'</div><div class="path">Apaga: '+x.copies.join("<br>")+'</div></span></label>').join("")
:"Nenhum duplicado grande encontrado. 🎉";}
async function delDup(){if(await delChecked("#dup","deepout"))loadDup();}
async function loadBig(){document.getElementById("bigold").textContent="Listando...";
let j=await(await fetch("/api/bigold?t="+t)).json();
document.getElementById("bigold").innerHTML=j.rows&&j.rows.length?j.rows.map(x=>
'<div class="row"><span>'+x.path+'<div class="reason">último uso: '+x.when+'</div></span><b>'+x.size+'</b></div>').join("")
:"Nenhum arquivo grande e antigo.";}
async function showText(url,outId,post){let o=document.getElementById(outId);o.style.display="block";o.textContent="Rodando... pode demorar.";
let j=await(await fetch(url,{method:post?"POST":"GET"})).json();o.textContent=j.out||"Pronto.";status();}
function winsxs(a){if(a=="clean"&&!confirm("Limpar o WinSxS com a ferramenta oficial da Microsoft?"))return;
showText("/api/winsxs?t="+t+"&action="+a,"winsxsout",true);}
function programs(){showText("/api/programs?t="+t,"progout");}
function health(){showText("/api/health?t="+t,"healthout");}
function schedule(a){showText("/api/schedule?t="+t+"&action="+a,"schedout",true);}
async function quit(){await fetch("/api/quit?t="+t,{method:"POST"});
document.body.innerHTML="<h1>App fechado ✅</h1><p class=sub>Pode fechar esta janela.</p>";}

// ---- WolfTune: categorias ----
let loadedCat={};
function showCat(c){
document.querySelectorAll("section").forEach(s=>s.classList.remove("on"));
let el=document.getElementById("cat-"+c); if(el)el.classList.add("on");
document.querySelectorAll(".cat").forEach(b=>b.classList.toggle("on",b.dataset.cat==c));
if(loadedCat[c])return; loadedCat[c]=true;
if(c=="limpeza"){loadDeep();loadUnused();loadLargest();}
if(c=="otimizacao")loadOpt();
if(c=="saude")loadHealth();
if(c=="relatorio")loadReport();
}
function esc(s){return String(s==null?"":s).replace(/[&<>"]/g,m=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;"}[m]));}
const LVL={"OK":'<span class="lvl-ok">✅ OK</span>',"CONFERIR":'<span class="lvl-conf">⚠️ CONFERIR</span>',"ESTRANHO":'<span class="lvl-est">🔴 ESTRANHO</span>'};
async function runScan(kind){
let box=document.getElementById("scan-"+kind);
box.innerHTML='<p class="sub">Varrendo... pode levar um minuto. Só leitura, nada é alterado.</p>';
let j;try{j=await(await fetch("/api/scan/"+kind+"?t="+t,{method:"POST"})).json();}
catch(e){box.innerHTML='<p class="sub">Erro: '+esc(e)+'</p>';return;}
if(j.error){box.innerHTML='<p class="sub">'+esc(j.error)+'</p>';return;}
let s=j.summary||{};
let html='<p><b>Resumo:</b> '+(s.ok||0)+' OK · '+(s.conferir||0)+' conferir · '+(s.estranho||0)+' estranho</p>';
html+='<p class="sub">Pra tirar algo suspeito da raiz, marca a caixa do item e clica em revisar. <b>Nada vem marcado</b> — programa conhecido que você usa normalmente não precisa tirar.</p>';
html+=(j.findings||[]).map(f=>{
let h='<div class="find">';
if(f.action&&f.action.removable)h+='<label style="display:flex;gap:10px;align-items:flex-start;cursor:pointer"><input type="checkbox" class="remchk" value="'+esc(f.action.id)+'" style="width:20px;height:20px;margin-top:2px"><span>';
h+=(LVL[f.level]||esc(f.level))+' <span class="name">'+esc(f.title)+'</span><div class="reason">'+esc(f.detail)+'</div>';
if(f.action&&f.action.removable){
h+='<div class="reason"><b>Se marcar e confirmar:</b> '+esc(f.action.whatHappens)+'</div>';
if(f.action.warning)h+='<div class="reason" style="color:#fdba74">'+esc(f.action.warning)+'</div>';
h+='</span></label>';
}else if(f.action&&f.action.guidance){
h+='<div class="reason"><b>Orientação:</b> '+esc(f.action.guidance)+'</div>';
}
return h+'</div>';}).join("");
html+='<button class="danger" onclick="reviewRemoval(\''+kind+'\')">Revisar remoção dos marcados</button>';
html+='<div id="remplan-'+kind+'"></div>';
if(j.note)html+='<p class="sub">'+esc(j.note)+'</p>';
box.innerHTML=html;
}
function markedRemovalIds(kind){
return [...document.querySelectorAll("#scan-"+kind+" .remchk:checked")].map(c=>c.value);}
async function reviewRemoval(kind){
let ids=markedRemovalIds(kind);
let box=document.getElementById("remplan-"+kind);
if(!ids.length){box.innerHTML='<p class="sub">Marca pelo menos um item primeiro — nada vem marcado de propósito.</p>';return;}
box.innerHTML='<p class="sub">Montando o plano...</p>';
let j;try{j=await(await fetch("/api/scan/removal/plan?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({ids})})).json();}
catch(e){box.innerHTML='<p class="sub">Erro: '+esc(e)+'</p>';return;}
if(j.error){box.innerHTML='<p class="sub">'+esc(j.error)+'</p>';return;}
window._remPlan={kind:kind,ids:ids};
let html='<div class="card" style="border-color:#7c2d12"><h3>⚠️ Confirmar remoção</h3>';
html+='<p class="sub">Estes são <b>exatamente</b> os itens marcados. Confere um por um antes de confirmar:</p>';
html+=(j.items||[]).map(it=>'<div class="find"><span class="name">'+esc(it.title)+'</span><div class="reason">'+esc(it.whatHappens)+'</div>'+(it.warning?'<div class="reason" style="color:#fdba74">'+esc(it.warning)+'</div>':'')+'</div>').join("");
(j.refused||[]).forEach(r=>{html+='<div class="reason">Recusado: '+esc(r)+'</div>';});
html+='<p class="sub">'+esc(j.note||"")+'</p>';
html+='<label style="display:flex;gap:10px;align-items:flex-start;cursor:pointer"><input type="checkbox" id="remack-'+kind+'" style="width:20px;height:20px"><span>Entendi o que vai acontecer com cada item acima e quero remover só os marcados.</span></label>';
html+='<p><button class="ghost" onclick="cancelRemoval(\''+kind+'\')">Cancelar (não faz nada)</button>';
html+='<button class="danger" onclick="executeRemoval(\''+kind+'\',false)">Remover os itens marcados</button></p>';
html+='<div id="remout-'+kind+'"></div></div>';
box.innerHTML=html;
}
function cancelRemoval(kind){
document.getElementById("remplan-"+kind).innerHTML='<p class="sub">Cancelado. Nada foi removido.</p>';}
async function executeRemoval(kind,withoutRestore){
let ack=document.getElementById("remack-"+kind);
if(!ack||!ack.checked){alert("Marca a caixinha de ciência primeiro, pra confirmar que entendeu.");return;}
let ids=(window._remPlan&&window._remPlan.kind==kind)?window._remPlan.ids:markedRemovalIds(kind);
let out=document.getElementById("remout-"+kind);
out.innerHTML='<p class="sub">Removendo... criando ponto de restauração antes. Não feche o app.</p>';
let j;try{j=await(await fetch("/api/scan/removal/execute?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({ids:ids,confirmed:true,ack:true,withoutRestorePoint:!!withoutRestore})})).json();}
catch(e){out.innerHTML='<p class="sub">Erro: '+esc(e)+'</p>';return;}
if(j.needsExtraConfirmation){
out.innerHTML='<p class="sub" style="color:#fdba74">'+esc(j.detail)+'</p>'+
'<button class="ghost" onclick="cancelRemoval(\''+kind+'\')">Cancelar</button>'+
'<button class="danger" onclick="executeRemoval(\''+kind+'\',true)">Continuar sem ponto de restauração</button>';
return;}
if(j.error){out.innerHTML='<p class="sub">'+esc(j.error)+'</p>';return;}
let html=j.restorePoint?'<p class="sub">'+esc(j.restorePoint)+'</p>':'';
html+=(j.results||[]).map(r=>'<div class="find">'+(r.ok?'<span class="lvl-ok">✅ OK</span>':'<span class="lvl-est">🔴 FALHOU</span>')+' <span class="name">'+esc(r.title)+'</span><div class="reason">'+esc(r.detail)+'</div></div>').join("");
(j.refused||[]).forEach(r=>{html+='<div class="reason">Recusado: '+esc(r)+'</div>';});
html+='<p class="sub">Confira em <b>Itens removidos e quarentena</b> aqui embaixo pra restaurar/desfazer, e roda a varredura de novo pra ver como ficou.</p>';
out.innerHTML=html;
loadRemovals();
}
async function loadRemovals(){
let box=document.getElementById("removals");
if(!box)return;
let j;try{j=await(await fetch("/api/scan/removals?t="+t)).json();}
catch(e){box.innerHTML='<p class="sub">Erro: '+esc(e)+'</p>';return;}
let html='';
let recs=(j.records||[]).slice().reverse();
html+=recs.length?recs.map(r=>'<div class="find"><span class="name">'+esc(r.title)+'</span> <span class="tag">'+esc(r.kind)+'</span><div class="reason">'+esc(r.when)+' · '+esc(r.detail)+(r.undone?' · <b>desfeito</b>':'')+'</div>'+
(!r.undone&&r.undoable&&!r.quarantineId?'<button class="ghost" onclick="undoRemoval(\''+esc(r.id)+'\')">Desfazer</button>':'')+'</div>').join("")
:'<p class="sub">Nada removido ainda.</p>';
let qs=(j.quarantine||[]).filter(q=>!q.restored&&!q.deleted);
html+='<h4>Quarentena'+(j.quarantineDir?' <span class="sub">('+esc(j.quarantineDir)+')</span>':'')+'</h4>';
html+=qs.length?qs.map(q=>'<div class="find"><span class="name">'+esc(q.title)+'</span><div class="path">Original: '+esc(q.originalPath)+'</div><div class="reason">'+esc(q.when)+' · hash '+esc(String(q.hash||"").slice(0,12))+'…</div>'+
'<button class="ghost" onclick="quarantineRestore(\''+esc(q.id)+'\')">Restaurar</button>'+
'<button class="danger" onclick="quarantineDelete(\''+esc(q.id)+'\')">Apagar da quarentena</button></div>').join("")
:'<p class="sub">Quarentena vazia.</p>';
box.innerHTML=html;
}
async function removalPost(url,body){
let j;try{j=await(await fetch(url+"?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(body)})).json();}
catch(e){alert("Erro: "+e);return;}
alert(j.detail||j.error||"Pronto.");
loadRemovals();
}
function undoRemoval(id){removalPost("/api/scan/removal/undo",{recordId:id});}
function quarantineRestore(id){removalPost("/api/scan/quarantine/restore",{id:id});}
function quarantineDelete(id){
if(!confirm("Apagar este arquivo da quarentena pra sempre?\nDepois disso não dá mais pra restaurar."))return;
removalPost("/api/scan/quarantine/delete",{id:id,confirmed:true});}
async function loadOpt(){
let j;try{j=await(await fetch("/api/opt/state?t="+t)).json();}
catch(e){document.getElementById("optwin").textContent="Erro ao ler o estado: "+e;return;}
if(j.error){document.getElementById("optwin").textContent=j.error;return;}
document.getElementById("optwin").innerHTML="Windows <b>"+esc(j.windows)+"</b> (build "+esc(j.build)+")"+
(j.restorePoint&&j.restorePoint.detail?" · "+esc(j.restorePoint.detail):"");
document.getElementById("optitems").innerHTML=(j.items||[]).map(it=>
'<div class="find"><span class="name">'+esc(it.title)+'</span> <span class="tag">risco '+esc(it.risk)+'</span>'+
' <span class="tag">'+esc(it.appliesTo)+'</span>'+
'<div class="reason"><b>O que faz:</b> '+esc(it.what)+'</div>'+
'<div class="reason"><b>Na prática:</b> '+esc(it.change)+'</div>'+
'<div class="reason"><b>Estado atual:</b> '+esc(it.state)+(it.note?" · "+esc(it.note):"")+'</div>'+
(it.state=="nao-se-aplica"?'':'<button onclick="optApply(\''+it.id+'\')">Aplicar</button>'+
(it.applied?'<button class="ghost" onclick="optUndo(\''+it.id+'\')">Desfazer</button>':''))+
'</div>').join("")||'<p class="sub">Nenhum item disponível.</p>';
document.getElementById("startup").innerHTML=(j.startup||[]).length?(j.startup||[]).map((s,i)=>
'<div class="find"><span class="name">'+esc(s.name)+'</span> <span class="tag">'+esc(s.source)+'</span>'+
'<div class="path">'+esc(s.command)+'</div>'+
'<div class="reason">Estado: '+(s.enabled?"<b>liga com o Windows</b>":"desligado pelo WolfTune")+'</div>'+
'<button class="ghost" onclick="optStartup('+i+','+(!s.enabled)+')">'+(s.enabled?"Desligar da inicialização":"Religar na inicialização")+'</button></div>').join("")
:'<p class="sub">Nenhum programa de inicialização encontrado.</p>';
window._startup=j.startup||[];
}
async function optPost(url,body,outId){
let o=document.getElementById(outId||"optout");o.style.display="block";o.textContent="Rodando...";
let j;try{j=await(await fetch(url+"?t="+t,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(body||{})})).json();}
catch(e){o.textContent="Erro: "+e;return null;}
o.textContent=(j.detail||j.error||"Pronto.")+(j.command?"\nComando executado: "+j.command:"");
return j;
}
async function restorePoint(){await optPost("/api/opt/restorepoint",{});loadOpt();}
async function optApply(id){if(!confirm("Aplicar esta otimização?\nO valor anterior fica guardado e dá pra desfazer."))return;
let j=await optPost("/api/opt/apply",{id});if(j&&j.ok)loadOpt();}
async function optUndo(id){let j=await optPost("/api/opt/undo",{id});if(j&&j.ok)loadOpt();}
async function optStartup(i,enabled){let s=(window._startup||[])[i];if(!s)return;
let j=await optPost("/api/opt/startup",{name:s.name,source:s.source,enabled});if(j&&j.ok)loadOpt();}
async function loadHealth(){
let box=document.getElementById("healthpc");box.innerHTML='<p class="sub">Lendo...</p>';
let j;try{j=await(await fetch("/api/healthpc?t="+t)).json();}
catch(e){box.innerHTML='<p class="sub">Erro: '+esc(e)+'</p>';return;}
let rows=[["Espaço livre no C:",j.diskFree+" de "+j.diskTotal+(j.diskFreePct?" ("+j.diskFreePct+" livre)":"")],
["Windows",j.windows||"-"],["Memória RAM",j.ramTotalGB?j.ramUsedGB+" GB em uso de "+j.ramTotalGB+" GB":"-"],
["Processador",j.cpu||"-"],["Uso do processador agora",j.cpuLoad!=null?j.cpuLoad+"%":"-"],
["Tempo ligado",j.uptimeHoras!=null?j.uptimeHoras+" horas":"-"],
["Administrador",j.admin?"sim":"não (algumas leituras ficam limitadas)"]];
box.innerHTML=rows.map(r=>'<div class="row"><span>'+r[0]+'</span><b>'+esc(r[1])+'</b></div>').join("")+
(j.note?'<p class="sub">'+esc(j.note)+'</p>':'')+
'<h4>Saúde do disco (SMART)</h4><pre>'+esc(j.smart||"-")+'</pre>';
}
async function loadLargest2(){
let box=document.getElementById("largest2");box.innerHTML='<p class="sub">Analisando... pode demorar.</p>';
let j=await(await fetch("/api/largest?t="+t)).json();
box.innerHTML=(j.rows||[]).map(x=>'<div class="row"><span style="padding-left:'+(x.depth*18)+'px">'+esc(x.path)+'</span><b>'+esc(x.size)+'</b></div>').join("")||"Nada encontrado.";
}
async function loadReport(){
let box=document.getElementById("report");
let j;try{j=await(await fetch("/api/report?t="+t)).json();}
catch(e){box.innerHTML='<p class="sub">Erro: '+esc(e)+'</p>';return;}
let html=(j.events||[]).length?j.events.map(e=>'<div class="find"><span class="name">'+esc(e.category)+" — "+esc(e.action)+'</span><div class="reason">'+esc(e.when)+(e.detail?" · "+esc(e.detail):"")+'</div></div>').join("")
:'<p class="sub">Nada feito ainda nesta sessão.</p>';
if((j.commands||[]).length)html+='<h4>Comandos PowerShell executados</h4><pre>'+esc(j.commands.map((c,i)=>(i+1)+") "+c).join("\n"))+'</pre>';
box.innerHTML=html;
}
function saveReport(){window.location="/api/report.txt?t="+t;setTimeout(loadReport,800);}

status();showCat("limpeza");
</script></body></html>`

// ---- Todas as opcoes do CMD dentro do app ----

func scanBigOld() []map[string]any {
	home, _ := os.UserHomeDir()
	var out []map[string]any
	for _, sub := range []string{"Downloads", "Desktop", "Documents", "Videos"} {
		for _, it := range scanDir(filepath.Join(home, sub), sub, 180*24*time.Hour, "") {
			if it.Size >= 500*1024*1024 {
				out = append(out, map[string]any{"path": it.Path, "size": fmtSize(it.Size),
					"when": it.Mod.Format("02/01/2006")})
			}
		}
	}
	return out
}

func scanDuplicates() []map[string]any {
	home, _ := os.UserHomeDir()
	bySize := map[int64][]string{}
	for _, sub := range []string{"Downloads", "Documents", "Videos", "Desktop", "Pictures"} {
		filepath.WalkDir(filepath.Join(home, sub), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if info, e := d.Info(); e == nil && info.Size() >= 100*1024*1024 {
				bySize[info.Size()] = append(bySize[info.Size()], p)
			}
			return nil
		})
	}
	var out []map[string]any
	for size, paths := range bySize {
		if len(paths) < 2 {
			continue
		}
		byHash := map[string][]string{}
		for _, p := range paths {
			if h, err := hashFile(p); err == nil {
				byHash[h] = append(byHash[h], p)
			}
		}
		for _, ps := range byHash {
			if len(ps) < 2 {
				continue
			}
			sort.Strings(ps)
			// registra as copias extras como um item apagavel (mantem a 1a)
			id := registerPaths(ps[1:], size*int64(len(ps)-1))
			out = append(out, map[string]any{"id": id, "size": fmtSize(size),
				"keep": ps[0], "copies": ps[1:], "bytes": size * int64(len(ps)-1)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["bytes"].(int64) > out[j]["bytes"].(int64) })
	return out
}

var appActs = map[string]DeepItem{}

func registerAct(it DeepItem) string {
	appMu.Lock()
	defer appMu.Unlock()
	appSeq++
	id := "p" + strconv.Itoa(appSeq)
	appActs[id] = it
	return id
}

var appPaths = map[string]struct {
	Paths []string
	Size  int64
}{}

func registerPaths(paths []string, size int64) string {
	appMu.Lock()
	defer appMu.Unlock()
	appSeq++
	id := "p" + strconv.Itoa(appSeq)
	appPaths[id] = struct {
		Paths []string
		Size  int64
	}{paths, size}
	return id
}
