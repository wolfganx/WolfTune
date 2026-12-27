package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Opcao 7 melhorada: soma tamanhos por pasta ate 4 niveis, numa passada so.
// Mostra o detalhe dentro de C:\Users\<usuario>, AppData etc.
func largestFoldersV2(reader *bufio.Reader) {
	drive := askDrive(reader, "C:")
	root := drive + `\`
	fmt.Printf("\n=== Maiores pastas de %s, com detalhe (pode demorar) ===\n", root)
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
		// soma o arquivo em cada pasta ancestral ate 4 niveis abaixo da raiz
		dir := filepath.Dir(p)
		for {
			rel, err := filepath.Rel(root, dir)
			if err != nil || rel == "." {
				break
			}
			depth := strings.Count(rel, `\`) + 1
			if depth <= 4 {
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
	fmt.Println("\nMaiores pastas (inclui subpastas da tua pasta pessoal e AppData):")
	shown := 0
	for _, f := range folders {
		if shown >= 30 {
			break
		}
		rel, _ := filepath.Rel(root, f.Path)
		depth := strings.Count(rel, `\`)
		fmt.Printf("%s%-58s %s\n", strings.Repeat("  ", depth), f.Path, fmtSize(f.Size))
		shown++
	}
	showFree(drive)
}

type Leftover struct {
	Name string
	Desc string
	Path string
	Size int64
}

// Opcao 12: remocao permanente de restos conhecidos, sem deixar a pasta pra tras.
func permanentRemoval(reader *bufio.Reader) {
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	progData := os.Getenv("ProgramData")
	if progData == "" {
		progData = `C:\ProgramData`
	}
	cands := []Leftover{
		{"Cache Naughty Dog (The Last of Us)", "shader/cache do jogo; recria se jogar de novo", filepath.Join(progData, "Naughty Dog"), 0},
		{"Instalador AMD antigo", "resto de instalacao de driver AMD", `C:\AMD`, 0},
		{"Instalador NVIDIA antigo", "resto de instalacao de driver NVIDIA", `C:\NVIDIA`, 0},
		{"Instalador Intel antigo", "resto de instalacao de driver Intel", `C:\Intel`, 0},
		{"Cache de shaders DirectX", "recria sozinho conforme os jogos abrem", filepath.Join(local, "D3DSCache"), 0},
		{"Relatorios de erro (CrashDumps)", "arquivos de crash de programas", filepath.Join(local, "CrashDumps"), 0},
		{"Cache Discord (Roaming)", "midias em cache; baixa de novo", filepath.Join(roam, "discord", "Cache"), 0},
		{"Cache Discord (Code Cache)", "cache de codigo; recria sozinho", filepath.Join(roam, "discord", "Code Cache"), 0},
	}
	var items []Leftover
	for _, c := range cands {
		if _, err := os.Stat(c.Path); err == nil {
			sz, _ := dirSize(c.Path)
			if sz > 0 {
				c.Size = sz
				items = append(items, c)
			}
		}
	}
	// pastas vazias deixadas por programas desinstalados
	empty := emptyFolders()
	fmt.Println("\n=== REMOCAO PERMANENTE (sem deixar resto) ===")
	fmt.Println("Apaga a pasta INTEIRA dos itens escolhidos, nao so o conteudo.")
	fmt.Println("Nada aqui e arquivo pessoal teu: e cache e resto de instalador.")
	if len(items) == 0 && len(empty) == 0 {
		fmt.Println("Nenhum resto conhecido encontrado. PC limpo nessa parte.")
		return
	}
	var total int64
	for i, it := range items {
		total += it.Size
		fmt.Printf("\n%d) %s - %s\n   %s\n   %s\n", i+1, it.Name, fmtSize(it.Size), it.Path, it.Desc)
	}
	if len(empty) > 0 {
		fmt.Printf("\n%d) Pastas VAZIAS de programas desinstalados - %d pastas (0 bytes, so sujeira visual)\n",
			len(items)+1, len(empty))
	}
	fmt.Printf("\nTotal recuperavel: %s\n", fmtSize(total))
	fmt.Print("\nDigite os numeros separados por virgula (ex: 1,2), TODOS, ou Enter para cancelar: ")
	s, _ := reader.ReadString('\n')
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		fmt.Println("Cancelado. Nada apagado.")
		return
	}
	var chosen []Leftover
	chooseEmpty := false
	if s == "TODOS" {
		chosen = items
		chooseEmpty = len(empty) > 0
	} else {
		for _, part := range strings.Split(s, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil {
				continue
			}
			if n >= 1 && n <= len(items) {
				chosen = append(chosen, items[n-1])
			} else if n == len(items)+1 && len(empty) > 0 {
				chooseEmpty = true
			}
		}
	}
	if len(chosen) == 0 && !chooseEmpty {
		fmt.Println("Nenhum numero valido. Nada apagado.")
		return
	}
	fmt.Println("\nSera apagado DE VEZ:")
	for _, c := range chosen {
		fmt.Println("-", c.Path, "("+fmtSize(c.Size)+")")
	}
	if chooseEmpty {
		fmt.Printf("- %d pastas vazias\n", len(empty))
	}
	fmt.Print("Digite APAGAR para confirmar: ")
	s, _ = reader.ReadString('\n')
	if strings.TrimSpace(s) != "APAGAR" {
		fmt.Println("Cancelado. Nada apagado.")
		return
	}
	var freed int64
	for _, c := range chosen {
		if err := os.RemoveAll(c.Path); err != nil {
			fmt.Println("Falhou (em uso? fecha o jogo/programa):", c.Path)
			// segunda tentativa apagando conteudo
			f, _, _ := deleteContents([]string{c.Path})
			freed += f
		} else {
			freed += c.Size
			fmt.Println("Removido de vez:", c.Name)
			logReport("Remocao permanente: " + c.Path + " (" + fmtSize(c.Size) + ")")
		}
		if _, err := os.Stat(c.Path); err == nil {
			fmt.Println("  Aviso: ainda sobrou algo em", c.Path, "- pode ser arquivo em uso.")
		}
	}
	if chooseEmpty {
		n := 0
		for _, p := range empty {
			if os.Remove(p) == nil { // Remove so apaga se estiver vazia de verdade
				n++
			}
		}
		fmt.Printf("%d pastas vazias removidas.\n", n)
		logReport(fmt.Sprintf("Pastas vazias removidas: %d", n))
	}
	fmt.Println("\nRemocao permanente concluida. Liberado:", fmtSize(freed))
	showFree("C:")
	fmt.Print("Rodar o TRIM agora pra SSD consolidar o espaco? (S/N): ")
	s, _ = reader.ReadString('\n')
	if strings.ToUpper(strings.TrimSpace(s)) == "S" {
		trimDrive("C:")
	}
}

func emptyFolders() []string {
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	var out []string
	for _, base := range []string{local, roam, `C:\ProgramData`, `C:\Program Files`, `C:\Program Files (x86)`} {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(base, e.Name())
			sub, err := os.ReadDir(p)
			if err == nil && len(sub) == 0 {
				out = append(out, p)
			}
		}
	}
	return out
}
