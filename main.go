// WolfTune - wolfganx_ (evolucao do LimpezaSSD v8)
// Apaga SOMENTE arquivos temporarios/cache antigos (>7 dias), apos confirmacao.
// Nunca apaga Documentos/Downloads/Area de Trabalho automaticamente:
// nesses lugares ele apenas LISTA arquivos grandes e antigos.
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Item struct {
	Path string
	Size int64
	Mod  time.Time
	Cat  string
}

func fmtSize(n int64) string {
	u := []string{"B", "KB", "MB", "GB", "TB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(u)-1 {
		f /= 1024
		i++
	}
	return fmt.Sprintf("%.2f %s", f, u[i])
}

func scanDir(root, cat string, olderThan time.Duration, onlyPrefix string) []Item {
	var out []Item
	if root == "" {
		return out
	}
	cutoff := time.Now().Add(-olderThan)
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
		if onlyPrefix != "" && !strings.HasPrefix(strings.ToLower(d.Name()), onlyPrefix) {
			return nil
		}
		info, e := d.Info()
		if e != nil || info.ModTime().After(cutoff) {
			return nil
		}
		out = append(out, Item{p, info.Size(), info.ModTime(), cat})
		return nil
	})
	return out
}

func categories() []Item {
	local := os.Getenv("LOCALAPPDATA")
	win := os.Getenv("WINDIR")
	if win == "" {
		win = `C:\Windows`
	}
	seen := map[string]bool{}
	var all []Item
	add := func(items []Item) {
		for _, it := range items {
			k := strings.ToLower(it.Path)
			if !seen[k] {
				seen[k] = true
				all = append(all, it)
			}
		}
	}
	d7 := 7 * 24 * time.Hour
	add(scanDir(os.Getenv("TEMP"), "Temp do usuario", d7, ""))
	if local != "" {
		add(scanDir(filepath.Join(local, "Temp"), "Temp do usuario", d7, ""))
		add(scanDir(filepath.Join(local, "Microsoft", "Windows", "Explorer"), "Cache de miniaturas", d7, "thumbcache"))
		add(scanDir(filepath.Join(local, "D3DSCache"), "Cache DirectX", d7, ""))
		add(scanDir(filepath.Join(local, "Microsoft", "Windows", "INetCache"), "Cache de internet", d7, ""))
		add(scanDir(filepath.Join(local, "CrashDumps"), "Relatorios de erro", d7, ""))
	}
	add(scanDir(filepath.Join(win, "Temp"), "Temp do Windows", d7, ""))
	add(scanDir(filepath.Join(win, "SoftwareDistribution", "Download"), "Cache Windows Update", 30*24*time.Hour, ""))
	return all
}

func report(items []Item) int64 {
	byCat := map[string]int64{}
	cnt := map[string]int{}
	var total int64
	for _, it := range items {
		byCat[it.Cat] += it.Size
		cnt[it.Cat]++
		total += it.Size
	}
	cats := make([]string, 0, len(byCat))
	for c := range byCat {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	fmt.Println("\n=== RESULTADO DA ANALISE (nada foi apagado ainda) ===")
	if len(items) == 0 {
		fmt.Println("Nenhum arquivo temporario antigo encontrado. SSD ja esta limpo nessa parte.")
	}
	for _, c := range cats {
		fmt.Printf("- %-24s %6d arquivos   %s\n", c, cnt[c], fmtSize(byCat[c]))
	}
	fmt.Printf("TOTAL que pode ser liberado: %s em %d arquivos\n", fmtSize(total), len(items))
	return total
}

func clean(items []Item) {
	var freed int64
	ok, fail := 0, 0
	for _, it := range items {
		if err := os.Remove(it.Path); err != nil {
			fail++ // arquivo em uso ou sem permissao: pula, sem forcar
		} else {
			ok++
			freed += it.Size
		}
	}
	fmt.Printf("\nLimpeza concluida: %d arquivos apagados, %s liberados.\n", ok, fmtSize(freed))
	logReport(fmt.Sprintf("Limpeza basica: %d arquivos, %s liberados", ok, fmtSize(freed)))
	showFree("C:")
	if fail > 0 {
		fmt.Printf("%d arquivos nao puderam ser apagados (em uso ou precisam de administrador). Normal.\n", fail)
	}
}

func bigOld() {
	home, _ := os.UserHomeDir()
	fmt.Println("\n=== Arquivos GRANDES (>500 MB) e ANTIGOS (sem uso ha 180+ dias) ===")
	fmt.Println("Isto e SO UMA LISTA. Nada sera apagado aqui. Voce decide arquivo por arquivo.")
	found := 0
	for _, sub := range []string{"Downloads", "Desktop", "Documents", "Videos"} {
		items := scanDir(filepath.Join(home, sub), sub, 180*24*time.Hour, "")
		for _, it := range items {
			if it.Size >= 500*1024*1024 {
				fmt.Printf("[%s] %s  (%s, ultimo uso %s)\n", sub, it.Path, fmtSize(it.Size), it.Mod.Format("02/01/2006"))
				found++
			}
		}
	}
	if found == 0 {
		fmt.Println("Nenhum arquivo grande e antigo encontrado nessas pastas.")
	}
}

func trim(reader *bufio.Reader) {
	drive := askDrive(reader, "C:")
	trimDrive(drive)
}

func trimDrive(drive string) {
	fmt.Printf("\nOtimizando o SSD (TRIM) na unidade %s ...\n", drive)
	fmt.Println("Se der erro de permissao, feche e abra o programa como Administrador.")
	cmd := exec.Command("defrag", drive, "/O")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Println("Nao foi possivel otimizar agora:", err)
	}
}

var appMode string // "1" no build do app grafico (sem CMD)

func removeFile(p string) error { return os.Remove(p) }

func main() {
	for _, a := range os.Args[1:] {
		if a == "/auto" {
			autoMode()
			return
		}
	}
	if appMode == "1" {
		if ensureAdmin() {
			return // reabriu elevado; esta instancia fecha
		}
		guiApp()
		return
	}
	for _, a := range os.Args[1:] {
		if a == "/gui" {
			gui()
			return
		}
	}
	reader := bufio.NewReader(os.Stdin)
	fmt.Println("==========================================")
	fmt.Println("  WOLFTUNE - limpeza, varredura e otimizacao")
	fmt.Println("==========================================")
	fmt.Println("Seguranca: so apaga temporarios/cache com mais de 7 dias,")
	fmt.Println("e somente depois que voce confirmar digitando APAGAR.")
	fmt.Println("Documentos, Downloads e Area de Trabalho NUNCA sao apagados.")
	showFree("C:")
	if elevate(reader) {
		return
	}
	logReport("Programa aberto")
	for {
		fmt.Println("\n1) Analisar e limpar temporarios/cache")
		fmt.Println("2) Listar arquivos grandes e antigos (so listar)")
		fmt.Println("3) Otimizar SSD (TRIM)")
		fmt.Println("4) LIMPEZA PROFUNDA (lixeira, navegadores, Windows.old...)")
		fmt.Println("5) Limpeza WinSxS (componentes do Windows Update)")
		fmt.Println("6) Arquivos duplicados grandes")
		fmt.Println("7) Maiores pastas do disco")
		fmt.Println("8) Programas instalados por tamanho")
		fmt.Println("9) Saude do SSD")
		fmt.Println("10) Agendar limpeza automatica mensal")
		fmt.Println("11) Interface grafica (abre no navegador)")
		fmt.Println("12) REMOCAO PERMANENTE de restos (Naughty Dog, AMD, pastas vazias...)")
		fmt.Println("13) IDENTIFICADOR de coisas nao usadas ocupando espaco")
		fmt.Println("0) Sair")
		fmt.Print("Escolha: ")
		opt, _ := reader.ReadString('\n')
		switch strings.TrimSpace(opt) {
		case "1":
			items := categories()
			total := report(items)
			if total == 0 {
				continue
			}
			fmt.Print("\nDigite APAGAR para confirmar a limpeza (ou Enter para cancelar): ")
			ans, _ := reader.ReadString('\n')
			if strings.TrimSpace(ans) == "APAGAR" {
				clean(items)
			} else {
				fmt.Println("Cancelado. Nada foi apagado.")
			}
		case "2":
			bigOld()
		case "3":
			trim(reader)
		case "4":
			deepClean(reader)
		case "5":
			winsxs(reader)
		case "6":
			duplicates(reader)
		case "7":
			largestFoldersV2(reader)
		case "8":
			installedPrograms()
		case "9":
			ssdHealth()
		case "10":
			schedule(reader)
		case "11":
			gui()
			return
		case "12":
			permanentRemoval(reader)
		case "13":
			unusedFinder(reader)
		case "0":
			fmt.Println("Falou!")
			return
		default:
			fmt.Println("Opcao invalida.")
		}
	}
}
