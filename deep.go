package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type DeepItem struct {
	Name  string
	Desc  string
	Paths []string // pastas/arquivos a apagar (conteudo)
	Size  int64
	Files int
	Act   string // "", "windowsold", "hibernate", "restore"
	Risky string // palavra de confirmacao extra, se houver
	Safe  bool   // cache/temp que recria sozinho: vem marcado no app
}

func dirSize(root string) (int64, int) {
	var sz int64
	n := 0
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
		if !d.IsDir() {
			if info, e := d.Info(); e == nil {
				sz += info.Size()
				n++
			}
		}
		return nil
	})
	return sz, n
}

func globDirs(patterns ...string) []string {
	var out []string
	for _, p := range patterns {
		m, _ := filepath.Glob(p)
		out = append(out, m...)
	}
	return out
}

func deepItems() []DeepItem {
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	win := os.Getenv("WINDIR")
	if win == "" {
		win = `C:\Windows`
	}
	drive := filepath.VolumeName(win)
	if drive == "" {
		drive = "C:"
	}
	var items []DeepItem
	mkSafe := func(name, desc string, paths []string, safe bool) {
		var sz int64
		n := 0
		var exist []string
		for _, p := range paths {
			if _, err := os.Stat(p); err == nil {
				s, c := dirSize(p)
				sz += s
				n += c
				exist = append(exist, p)
			}
		}
		if len(exist) > 0 && sz > 0 {
			items = append(items, DeepItem{Name: name, Desc: desc, Paths: exist, Size: sz, Files: n, Safe: safe})
		}
	}
	mkAct := func(name, desc string, paths []string, safe bool, act string) {
		before := len(items)
		mkSafe(name, desc, paths, safe)
		if len(items) > before {
			items[len(items)-1].Act = act
		}
	}
	// Lixeira
	mkAct("Lixeira", "tudo que esta na lixeira vai embora de vez",
		[]string{filepath.Join(drive+`\`, "$Recycle.Bin")}, false, "recycle")
	// Navegadores
	var browser []string
	for _, base := range []string{
		filepath.Join(local, "BraveSoftware", "Brave-Browser", "User Data"),
		filepath.Join(local, "Google", "Chrome", "User Data"),
		filepath.Join(local, "Microsoft", "Edge", "User Data"),
	} {
		browser = append(browser, globDirs(
			filepath.Join(base, "*", "Cache", "Cache_Data"),
			filepath.Join(base, "*", "Code Cache"),
			filepath.Join(base, "*", "GPUCache"),
		)...)
	}
	mkSafe("Cache dos navegadores (Brave/Chrome/Edge)", "sites recarregam do zero depois; senhas e historico ficam", browser, true)
	// Apps
	mkSafe("Cache do Discord", "imagens/midias em cache; ele baixa de novo quando precisar",
		globDirs(filepath.Join(local, "Discord", "Cache"), filepath.Join(roam, "discord", "Cache"), filepath.Join(roam, "discord", "Code Cache")), true)
	mkSafe("Cache do Spotify", "musicas em cache; baixa de novo ao ouvir",
		globDirs(filepath.Join(local, "Spotify", "Storage"), filepath.Join(roam, "Spotify", "Storage")), true)
	mkSafe("Cache de shaders da Steam", "jogos recompilam shader na 1a vez (pode travar um pouco no inicio)",
		[]string{`C:\Program Files (x86)\Steam\steamapps\shadercache`, `C:\Program Files\Steam\steamapps\shadercache`}, true)
	mkSafe("Cache Delivery Optimization", "arquivos de atualizacao ja instalados",
		[]string{filepath.Join(win, "SoftwareDistribution", "DeliveryOptimization")}, true)
	// Caches recentes que pesam de verdade (v6: o identificador antigo so via coisa de 180+ dias)
	progData := os.Getenv("ProgramData")
	if progData == "" {
		progData = `C:\ProgramData`
	}
	mkSafe("Cache de shaders do GTA VI (vodka)", "o jogo esta no HD, mas esse cache fica no SSD e cresce a cada atualizacao; ele recria sozinho (1a abertura pode demorar mais)",
		[]string{filepath.Join(roam, "app.skuza.vodka", "cache")}, true)
	mkSafe("Cache de shaders NVIDIA + DirectX", "recria sozinho conforme os jogos abrem",
		[]string{filepath.Join(local, "NVIDIA", "DXCache"), filepath.Join(local, "NVIDIA", "GLCache"),
			filepath.Join(local, "D3DSCache"), filepath.Join(progData, "NVIDIA Corporation", "NV_Cache")}, true)
	mkSafe("Temporarios (usuario + Windows)", "arquivos temporarios; os que estiverem em uso sao pulados",
		[]string{filepath.Join(local, "Temp"), filepath.Join(win, "Temp")}, true)
	mkAct("Cache do Windows Update (Download)", "instaladores de atualizacao ja baixados; o Windows baixa de novo se precisar (precisa Administrador)",
		[]string{filepath.Join(win, "SoftwareDistribution", "Download")}, true, "windowsupdate")
	mkSafe("Relatorios de erro e crash dumps", "logs de travamento antigos",
		[]string{filepath.Join(local, "CrashDumps"), filepath.Join(progData, "Microsoft", "Windows", "WER"),
			filepath.Join(win, "Minidump"), filepath.Join(local, "Microsoft", "Windows", "INetCache")}, true)
	mkSafe("Cache Naughty Dog (The Last of Us)", "cache/shader do jogo; recria sozinho",
		[]string{filepath.Join(progData, "Naughty Dog")}, true)

	// ---- v8: deteccao mais completa do que ocupa espaco de verdade ----
	home, _ := os.UserHomeDir()
	mkSafe("Cache do Firefox", "sites recarregam do zero depois; senhas e historico ficam",
		globDirs(filepath.Join(roam, "Mozilla", "Firefox", "Profiles", "*", "cache2"),
			filepath.Join(local, "Mozilla", "Firefox", "Profiles", "*", "cache2")), true)
	mkSafe("Cache de miniaturas e icones", "o Explorer recria as miniaturas conforme as pastas abrem",
		[]string{filepath.Join(local, "Microsoft", "Windows", "Explorer")}, true)
	mkSafe("Cache de shaders AMD/Intel", "recria sozinho conforme os jogos abrem",
		[]string{filepath.Join(local, "AMD", "DxCache"), filepath.Join(local, "AMD", "GLCache"),
			filepath.Join(local, "Intel", "ShaderCache")}, true)
	mkSafe("Cache de apps (Teams/VS Code/WhatsApp)", "cache de interface/midia; logins e conversas ficam",
		globDirs(filepath.Join(roam, "Microsoft", "Teams", "Cache"),
			filepath.Join(roam, "Code", "Cache"), filepath.Join(roam, "Code", "CachedData"),
			filepath.Join(local, "Packages", "*WhatsApp*", "LocalCache")), true)
	mkSafe("Cache de launchers (Epic/EA/Battle.net)", "cache de loja/imagens; os jogos instalados ficam",
		globDirs(filepath.Join(local, "EpicGamesLauncher", "Saved", "webcache*"),
			filepath.Join(local, "Electronic Arts", "EA Desktop", "cache"),
			filepath.Join(progData, "Battle.net", "Cache")), true)
	mkSafe("Logs do Windows (CBS/DISM/instalacao)", "registros antigos de atualizacao e instalacao",
		[]string{filepath.Join(win, "Logs", "CBS"), filepath.Join(win, "Logs", "DISM"),
			filepath.Join(win, "Panther"), filepath.Join(win, "inf", "setupapi.dev.log")}, true)
	mkSafe("Dump de memoria e LiveKernelReports", "arquivos de diagnostico de tela azul/travamento",
		[]string{filepath.Join(win, "MEMORY.DMP"), filepath.Join(win, "LiveKernelReports")}, true)
	// Caches de desenvolvimento: recriam, mas a proxima instalacao baixa tudo
	// de novo -- por isso vem DESMARCADO (conferir), nao no pacote seguro.
	mkSafe("Cache de desenvolvimento (npm/pip/NuGet/Gradle)", "pacotes baixados; a proxima instalacao baixa de novo (pode demorar)",
		[]string{filepath.Join(local, "npm-cache"), filepath.Join(local, "pip", "cache"),
			filepath.Join(home, ".nuget", "packages"), filepath.Join(home, ".gradle", "caches")}, false)
	mkSafe("Historico de verificacoes do Defender", "registros de scans antigos do antivirus do Windows",
		[]string{filepath.Join(progData, "Microsoft", "Windows Defender", "Scans", "History")}, false)
	// Windows.old
	if sz, n := dirSize(filepath.Join(drive+`\`, "Windows.old")); sz > 0 {
		items = append(items, DeepItem{
			Name: "Windows.old (versao antiga do Windows)", Size: sz, Files: n,
			Desc:  "ATENCAO: depois de apagar NAO da pra voltar pra versao anterior do Windows",
			Paths: []string{filepath.Join(drive+`\`, "Windows.old")}, Act: "windowsold", Risky: "WINDOWSOLD",
		})
	}
	// Hibernacao
	if info, err := os.Stat(filepath.Join(drive+`\`, "hiberfil.sys")); err == nil && info.Size() > 0 {
		items = append(items, DeepItem{
			Name: "Arquivo de hibernacao (hiberfil.sys)", Size: info.Size(), Files: 1,
			Desc: "desliga a hibernacao e a Inicializacao Rapida do Windows", Act: "hibernate", Risky: "HIBERNAR",
		})
	}
	// Pontos de restauracao (tamanho via vssadmin, so admin ve)
	items = append(items, DeepItem{
		Name: "Ponto de restauracao mais antigo", Act: "restore", Risky: "RESTAURACAO",
		Desc: "apaga SO o ponto mais antigo; os recentes ficam (precisa Administrador)",
	})
	_ = time.Now
	sort.Slice(items, func(i, j int) bool { return items[i].Size > items[j].Size })
	return items
}

// longPath evita o limite antigo de 260 caracteres do Windows em caches profundos.
func longPath(p string) string {
	if runtime.GOOS != "windows" || strings.HasPrefix(p, `\\?\`) {
		return p
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return `\\?\` + strings.ReplaceAll(p, "/", `\`)
	}
	return p
}

func removeOne(p string) error {
	lp := longPath(p)
	// Caches de GPU/navegador costumam vir somente-leitura; sem tirar o atributo,
	// o Windows recusa a exclusao mesmo para o dono da pasta.
	_ = os.Chmod(lp, 0777)
	var err error
	for i := 0; i < 3; i++ {
		err = os.Remove(lp)
		if err == nil || os.IsNotExist(err) {
			return nil
		}
		_ = os.Chmod(lp, 0777)
		time.Sleep(120 * time.Millisecond)
	}
	return err
}

// forceRemovePath apaga arquivo ou pasta inteira, arquivo por arquivo.
// Diferente de os.RemoveAll, ele continua nos demais arquivos quando um esta
// em uso, tira somente-leitura e conta somente o que realmente saiu.
func forceRemovePath(root string) (int64, int, int) {
	info, err := os.Lstat(root)
	if err != nil {
		return 0, 0, 0
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		if removeOne(root) != nil {
			return 0, 0, 1
		}
		return info.Size(), 1, 0
	}
	type node struct {
		path  string
		size  int64
		isDir bool
	}
	var nodes []node
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == root {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			nodes = append(nodes, node{p, 0, false})
			return nil
		}
		if d.IsDir() {
			nodes = append(nodes, node{p, 0, true})
			return nil
		}
		var sz int64
		if fi, e := d.Info(); e == nil {
			sz = fi.Size()
		}
		nodes = append(nodes, node{p, sz, false})
		return nil
	})
	// Mais profundos primeiro: arquivos, depois as pastas ja vazias.
	sort.Slice(nodes, func(i, j int) bool {
		return strings.Count(nodes[i].path, string(os.PathSeparator)) >
			strings.Count(nodes[j].path, string(os.PathSeparator))
	})
	var freed int64
	ok, fail := 0, 0
	for _, n := range nodes {
		if removeOne(n.path) != nil {
			fail++
		} else {
			ok++
			freed += n.size
		}
	}
	if removeOne(root) != nil {
		fail++
	} else {
		ok++
	}
	return freed, ok, fail
}

func deleteContents(paths []string) (int64, int, int) {
	var freed int64
	ok, fail := 0, 0
	for _, root := range paths {
		info, err := os.Lstat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			f, o, fl := forceRemovePath(root)
			freed += f
			ok += o
			fail += fl
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			// Sem permissao para listar: tenta a pasta inteira.
			f, o, fl := forceRemovePath(root)
			freed += f
			ok += o
			fail += fl
			continue
		}
		for _, e := range entries {
			f, o, fl := forceRemovePath(filepath.Join(root, e.Name()))
			freed += f
			ok += o
			fail += fl
		}
	}
	return freed, ok, fail
}

func remainingSize(paths []string) int64 {
	var total int64
	for _, p := range paths {
		if info, err := os.Lstat(p); err == nil {
			if info.IsDir() {
				sz, _ := dirSize(p)
				total += sz
			} else {
				total += info.Size()
			}
		}
	}
	return total
}

func deepClean(reader *bufio.Reader) {
	fmt.Println("\n=== LIMPEZA PROFUNDA (analise) ===")
	fmt.Println("Nada e apagado automaticamente. Voce escolhe os numeros.")
	items := deepItems()
	if len(items) == 0 {
		fmt.Println("Nada encontrado para limpeza profunda.")
		return
	}
	var total int64
	for i, it := range items {
		sz := "tamanho nao medido"
		if it.Size > 0 {
			sz = fmtSize(it.Size)
			total += it.Size
		}
		fmt.Printf("\n%d) %s - %s (%d arquivos)\n   %s\n", i+1, it.Name, sz, it.Files, it.Desc)
	}
	fmt.Printf("\nTotal medido: %s\n", fmtSize(total))
	fmt.Print("\nDigite os numeros separados por virgula (ex: 1,2,4) ou Enter para cancelar: ")
	ans, _ := reader.ReadString('\n')
	ans = strings.TrimSpace(ans)
	if ans == "" {
		fmt.Println("Cancelado. Nada foi apagado.")
		return
	}
	var chosen []DeepItem
	for _, part := range strings.Split(ans, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err == nil && n >= 1 && n <= len(items) {
			chosen = append(chosen, items[n-1])
		}
	}
	if len(chosen) == 0 {
		fmt.Println("Nenhum numero valido. Nada foi apagado.")
		return
	}
	fmt.Println("\nVoce escolheu:")
	for _, c := range chosen {
		fmt.Println("-", c.Name)
	}
	fmt.Print("Digite APAGAR para confirmar: ")
	ans, _ = reader.ReadString('\n')
	if strings.TrimSpace(ans) != "APAGAR" {
		fmt.Println("Cancelado. Nada foi apagado.")
		return
	}
	for _, c := range chosen {
		if c.Risky != "" {
			fmt.Printf("\nITEM DE RISCO: %s\n%s\nDigite %s para confirmar esse item (ou Enter para pular): ", c.Name, c.Desc, c.Risky)
			a, _ := reader.ReadString('\n')
			if strings.TrimSpace(a) != c.Risky {
				fmt.Println("Pulado:", c.Name)
				continue
			}
		}
		switch c.Act {
		case "hibernate":
			cmd := exec.Command("powercfg", "/hibernate", "off")
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				fmt.Println("Falhou (precisa Administrador?):", err)
			} else {
				fmt.Println("Hibernacao desligada, espaco liberado:", fmtSize(c.Size))
			}
		case "restore":
			cmd := exec.Command("vssadmin", "delete", "shadows", "/for=C:", "/oldest", "/quiet")
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				fmt.Println("Falhou (precisa Administrador?):", err)
			} else {
				fmt.Println("Ponto de restauracao mais antigo apagado.")
			}
		case "windowsold":
			fmt.Println("Apagando Windows.old (pode demorar)...")
			exec.Command("takeown", "/F", c.Paths[0], "/R", "/D", "Y").Run()
			exec.Command("icacls", c.Paths[0], "/grant", "administrators:F", "/T", "/Q").Run()
			freed, ok, fail := deleteContents(c.Paths)
			forceRemovePath(c.Paths[0])
			fmt.Printf("Windows.old: %s liberados (%d itens, %d falhas). Se sobrar resto, use Limpeza de Disco do Windows.\n", fmtSize(freed), ok, fail)
		case "recycle":
			exec.Command("powershell", "-NoProfile", "-Command", "Clear-RecycleBin -Force -ErrorAction SilentlyContinue").Run()
			freed, ok, fail := deleteContents(c.Paths)
			fmt.Printf("%s: %s liberados (%d itens apagados, %d falhas/em uso)\n", c.Name, fmtSize(freed), ok, fail)
		case "windowsupdate":
			if isAdmin() {
				exec.Command("net", "stop", "wuauserv").Run()
				exec.Command("net", "stop", "bits").Run()
			}
			freed, ok, fail := deleteContents(c.Paths)
			if isAdmin() {
				exec.Command("net", "start", "bits").Run()
				exec.Command("net", "start", "wuauserv").Run()
			}
			fmt.Printf("%s: %s liberados (%d itens apagados, %d falhas/em uso)\n", c.Name, fmtSize(freed), ok, fail)
		default:
			freed, ok, fail := deleteContents(c.Paths)
			fmt.Printf("%s: %s liberados (%d itens apagados, %d falhas/em uso)\n", c.Name, fmtSize(freed), ok, fail)
		}
	}
	fmt.Println("\nLimpeza profunda concluida.")
}
