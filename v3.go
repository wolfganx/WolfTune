package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func logReport(msg string) {
	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	f, err := os.OpenFile(filepath.Join(dir, "WolfTune-relatorio.txt"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "[%s] %s\n", time.Now().Format("02/01/2006 15:04:05"), msg)
}

func showFree(drive string) {
	free, total := freeSpace(drive)
	if total > 0 {
		fmt.Printf("Unidade %s: %s livres de %s (%.0f%% livre)\n",
			drive, fmtSize(int64(free)), fmtSize(int64(total)), float64(free)*100/float64(total))
	}
}

func askDrive(reader *bufio.Reader, def string) string {
	fmt.Printf("Unidade (Enter = %s): ", def)
	s, _ := reader.ReadString('\n')
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return def
	}
	s = strings.TrimSuffix(s, `\`)
	if len(s) == 1 {
		s += ":"
	}
	return s
}

func elevate(reader *bufio.Reader) bool {
	if isAdmin() {
		return false
	}
	fmt.Println("\nVoce nao esta como Administrador. Algumas limpezas (TRIM, Windows.old,")
	fmt.Println("restauracao) precisam disso.")
	fmt.Print("Reabrir como Administrador agora? (S/N): ")
	s, _ := reader.ReadString('\n')
	if strings.ToUpper(strings.TrimSpace(s)) != "S" {
		fmt.Println("Beleza, seguindo sem administrador.")
		return false
	}
	exe, _ := os.Executable()
	cmd := exec.Command("powershell", "-NoProfile", "-Command",
		fmt.Sprintf("Start-Process -FilePath '%s' -Verb RunAs", strings.ReplaceAll(exe, "'", "''")))
	if err := cmd.Start(); err != nil {
		fmt.Println("Nao consegui reabrir elevado:", err)
		return false
	}
	fmt.Println("Reabrindo como Administrador... pode fechar esta janela.")
	return true
}

func winsxs(reader *bufio.Reader) {
	fmt.Println("\n=== Limpeza de componentes do Windows (WinSxS) ===")
	fmt.Println("Analisando com a ferramenta oficial da Microsoft (DISM)...")
	cmd := exec.Command("DISM", "/Online", "/Cleanup-Image", "/AnalyzeComponentStore")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Run()
	fmt.Print("\nDigite LIMPAR para rodar a limpeza oficial (ou Enter para cancelar): ")
	s, _ := reader.ReadString('\n')
	if strings.TrimSpace(s) != "LIMPAR" {
		fmt.Println("Cancelado.")
		return
	}
	before, _ := freeSpace("C:")
	cmd = exec.Command("DISM", "/Online", "/Cleanup-Image", "/StartComponentCleanup")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Println("Falhou (precisa Administrador?):", err)
		return
	}
	after, _ := freeSpace("C:")
	gain := int64(after) - int64(before)
	fmt.Println("WinSxS limpo. Espaco ganho:", fmtSize(gain))
	logReport("WinSxS limpo, ganho " + fmtSize(gain))
	showFree("C:")
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func duplicates(reader *bufio.Reader) {
	home, _ := os.UserHomeDir()
	fmt.Println("\n=== Arquivos duplicados grandes (>100 MB) ===")
	fmt.Println("Procurando em Downloads, Documentos, Videos, Area de Trabalho e Imagens...")
	fmt.Println("Pode demorar conforme o tamanho dos arquivos.")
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
	type Group struct {
		Size  int64
		Paths []string
	}
	var groups []Group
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
			if len(ps) >= 2 {
				sort.Strings(ps)
				groups = append(groups, Group{size, ps})
			}
		}
	}
	if len(groups) == 0 {
		fmt.Println("Nenhum duplicado grande encontrado. Boa!")
		return
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Size > groups[j].Size })
	var waste int64
	for i, g := range groups {
		waste += g.Size * int64(len(g.Paths)-1)
		fmt.Printf("\nGrupo %d - %s cada, %d copias:\n", i+1, fmtSize(g.Size), len(g.Paths))
		for j, p := range g.Paths {
			tag := "apagar"
			if j == 0 {
				tag = "MANTER"
			}
			fmt.Printf("  [%s] %s\n", tag, p)
		}
	}
	fmt.Printf("\nEspaco desperdicado com copias: %s\n", fmtSize(waste))
	fmt.Print("Digite os grupos para apagar as copias extras (ex: 1,3), TODOS, ou Enter para cancelar: ")
	s, _ := reader.ReadString('\n')
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		fmt.Println("Cancelado. Nada apagado.")
		return
	}
	var chosen []Group
	if s == "TODOS" {
		chosen = groups
	} else {
		for _, part := range strings.Split(s, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && n >= 1 && n <= len(groups) {
				chosen = append(chosen, groups[n-1])
			}
		}
	}
	fmt.Print("Digite APAGAR para confirmar (a 1a copia de cada grupo fica): ")
	s, _ = reader.ReadString('\n')
	if strings.TrimSpace(s) != "APAGAR" {
		fmt.Println("Cancelado. Nada apagado.")
		return
	}
	var freed int64
	for _, g := range chosen {
		for _, p := range g.Paths[1:] {
			if err := os.Remove(p); err == nil {
				freed += g.Size
				logReport("Duplicado apagado: " + p)
			} else {
				fmt.Println("Falhou:", p, err)
			}
		}
	}
	fmt.Println("Duplicados apagados. Liberado:", fmtSize(freed))
	showFree("C:")
}

func largestFolders(reader *bufio.Reader) {
	drive := askDrive(reader, "C:")
	root := drive + `\`
	fmt.Printf("\n=== Maiores pastas de %s (pode demorar) ===\n", root)
	type F struct {
		Path string
		Size int64
	}
	var folders []F
	entries, err := os.ReadDir(root)
	if err != nil {
		fmt.Println("Nao consegui ler a unidade:", err)
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(root, e.Name())
		sz, _ := dirSize(p)
		folders = append(folders, F{p, sz})
		// segundo nivel nas pastas grandes de usuario/sistema
		if sub, err := os.ReadDir(p); err == nil {
			for _, se := range sub {
				if se.IsDir() {
					sp := filepath.Join(p, se.Name())
					ssz, _ := dirSize(sp)
					if ssz >= 1024*1024*1024 {
						folders = append(folders, F{sp, ssz})
					}
				}
			}
		}
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].Size > folders[j].Size })
	fmt.Println("\nTop 20 pastas por tamanho:")
	for i, f := range folders {
		if i >= 20 {
			break
		}
		fmt.Printf("%2d) %-55s %s\n", i+1, f.Path, fmtSize(f.Size))
	}
	showFree(drive)
}

func installedPrograms() {
	fmt.Println("\n=== Programas instalados por tamanho ===")
	fmt.Println("(data = instalacao; o Windows nao guarda 'ultimo uso' confiavel)")
	ps := `Get-ItemProperty HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*,HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*,HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\* -ErrorAction SilentlyContinue | Where-Object DisplayName | Sort-Object EstimatedSize -Descending | Select-Object -First 30 @{n='Programa';e={$_.DisplayName}}, @{n='TamanhoMB';e={[math]::Round($_.EstimatedSize/1024)}}, InstallDate | Format-Table -AutoSize`
	cmd := exec.Command("powershell", "-NoProfile", "-Command", ps)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Run()
	fmt.Println("Pra desinstalar: Configuracoes > Aplicativos. Eu nao desinstalo nada sozinho.")
}

func ssdHealth() {
	fmt.Println("\n=== Saude do SSD/HD ===")
	ps := `Get-PhysicalDisk | ForEach-Object { $d=$_; $r=$d | Get-StorageReliabilityCounter -ErrorAction SilentlyContinue; [PSCustomObject]@{Disco=$d.FriendlyName; Tipo=$d.MediaType; Saude=$d.HealthStatus; TamanhoGB=[math]::Round($d.Size/1GB); Temperatura=$r.Temperature; Desgaste=$r.Wear; HorasLigado=$r.PowerOnHours} } | Format-List`
	cmd := exec.Command("powershell", "-NoProfile", "-Command", ps)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Println("Nao consegui ler a saude (tente como Administrador):", err)
	}
	fmt.Println("Desgaste (Wear) perto de 100 = SSD no fim da vida. Temperatura ideal: abaixo de 60C.")
}

func schedule(reader *bufio.Reader) {
	exe, _ := os.Executable()
	fmt.Println("\n=== Limpeza automatica mensal ===")
	fmt.Println("1) Agendar: dia 1 de cada mes, 10h, so temporarios/cache antigos")
	fmt.Println("2) Remover o agendamento")
	fmt.Println("0) Voltar")
	fmt.Print("Escolha: ")
	s, _ := reader.ReadString('\n')
	switch strings.TrimSpace(s) {
	case "1":
		cmd := exec.Command("schtasks", "/Create", "/TN", "WolfTune", "/TR",
			fmt.Sprintf(`"%s" /auto`, exe), "/SC", "MONTHLY", "/D", "1", "/ST", "10:00", "/RL", "HIGHEST", "/F")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Println("Falhou (precisa Administrador?):", err)
		} else {
			fmt.Println("Agendado! Todo dia 1, as 10h, ele limpa os temporarios sozinho e grava no relatorio.")
			logReport("Agendamento mensal criado")
		}
	case "2":
		cmd := exec.Command("schtasks", "/Delete", "/TN", "WolfTune", "/F")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.Run()
		fmt.Println("Agendamento removido (se existia).")
	}
}

func autoMode() {
	items := categories()
	before, _ := freeSpace("C:")
	var freed int64
	ok := 0
	for _, it := range items {
		if err := os.Remove(it.Path); err == nil {
			ok++
			freed += it.Size
		}
	}
	after, _ := freeSpace("C:")
	logReport(fmt.Sprintf("Automatico mensal: %d arquivos, %s liberados (livre %s -> %s)",
		ok, fmtSize(freed), fmtSize(int64(before)), fmtSize(int64(after))))
}
