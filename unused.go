package main

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Unused struct {
	Name   string
	Reason string
	Path   string // arquivo/pasta a apagar (vazio se for programa)
	Size   int64
	Uninst string // comando de desinstalacao, se for programa
}

// Opcao 13: identificador de coisas nao usadas ocupando espaco.
func unusedFinder(reader *bufio.Reader) {
	home, _ := os.UserHomeDir()
	local := os.Getenv("LOCALAPPDATA")
	roam := os.Getenv("APPDATA")
	fmt.Println("\n=== IDENTIFICADOR DE COISAS NAO USADAS ===")
	fmt.Println("Procurando o que ocupa espaco e voce nao usa ha tempos...")
	fmt.Println("Pode demorar um pouco. Nada e apagado sem voce escolher e confirmar.")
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
	// 1) Arquivos grandes parados ha 180+ dias nas pastas pessoais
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
				add(Unused{d.Name(), fmt.Sprintf("arquivo grande em %s, sem mexer ha %d dias", sub, days), p, info.Size(), ""})
			} else if sub == "Downloads" && isInstaller && info.Size() >= 50*1024*1024 && days >= 90 {
				add(Unused{d.Name(), fmt.Sprintf("instalador/compactado em Downloads ha %d dias (ja instalou, provavelmente nao precisa)", days), p, info.Size(), ""})
			}
			return nil
		})
	}
	// 2) Pastas pesadas de AppData/ProgramData paradas ha 180+ dias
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
			sz, _ := dirSize(p)
			if sz >= 300*1024*1024 {
				add(Unused{e.Name(), fmt.Sprintf("pasta de dados sem mexer ha %d dias (programa provavelmente abandonado/desinstalado)", days), p, sz, ""})
			}
		}
	}
	// 3) Programas grandes instalados ha muito tempo
	for _, pr := range oldPrograms() {
		add(pr)
	}
	if len(items) == 0 {
		fmt.Println("\nNada esquecido encontrado. Teu PC ta enxuto, meu mano.")
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Size > items[j].Size })
	if len(items) > 40 {
		items = items[:40]
	}
	var total int64
	for i, it := range items {
		total += it.Size
		kind := "apagar de vez"
		if it.Uninst != "" {
			kind = "DESINSTALAR pelo desinstalador oficial"
		}
		fmt.Printf("\n%d) %s - %s [%s]\n   %s\n", i+1, it.Name, fmtSize(it.Size), kind, it.Reason)
		if it.Path != "" {
			fmt.Println("  ", it.Path)
		}
	}
	fmt.Printf("\nTotal identificado: %s em %d itens\n", fmtSize(total), len(items))
	fmt.Print("\nDigite os numeros separados por virgula (ex: 1,3,5), TODOS, ou Enter para cancelar: ")
	s, _ := reader.ReadString('\n')
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		fmt.Println("Cancelado. Nada apagado.")
		return
	}
	var chosen []Unused
	if s == "TODOS" {
		chosen = items
	} else {
		for _, part := range strings.Split(s, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && n >= 1 && n <= len(items) {
				chosen = append(chosen, items[n-1])
			}
		}
	}
	if len(chosen) == 0 {
		fmt.Println("Nenhum numero valido. Nada apagado.")
		return
	}
	fmt.Println("\nSera removido PERMANENTEMENTE:")
	for _, c := range chosen {
		fmt.Println("-", c.Name, "("+fmtSize(c.Size)+")")
	}
	fmt.Print("Digite APAGAR para confirmar: ")
	s, _ = reader.ReadString('\n')
	if strings.TrimSpace(s) != "APAGAR" {
		fmt.Println("Cancelado. Nada apagado.")
		return
	}
	var freed int64
	for _, c := range chosen {
		if c.Uninst != "" {
			fmt.Println("\nAbrindo desinstalador de:", c.Name)
			fmt.Println("Segue as telas dele ate o fim, depois volta aqui.")
			cmd := exec.Command("cmd", "/C", c.Uninst)
			cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
			cmd.Run()
			fmt.Println("Desinstalador fechou. Se sobrar pasta dele, a opcao 12 limpa os restos.")
			logReport("Desinstalacao iniciada: " + c.Name)
			continue
		}
		if err := os.RemoveAll(c.Path); err != nil {
			fmt.Println("Falhou (em uso?):", c.Path)
		} else {
			freed += c.Size
			fmt.Println("Removido de vez:", c.Name)
			logReport("Nao usado removido: " + c.Path + " (" + fmtSize(c.Size) + ")")
		}
	}
	fmt.Println("\nConcluido. Liberado de vez:", fmtSize(freed))
	showFree("C:")
	fmt.Print("Rodar o TRIM agora? (S/N): ")
	s, _ = reader.ReadString('\n')
	if strings.ToUpper(strings.TrimSpace(s)) == "S" {
		trimDrive("C:")
	}
}

func oldPrograms() []Unused {
	ps := `Get-ItemProperty HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*,HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*,HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\* -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -and $_.EstimatedSize -gt 512000 -and $_.UninstallString } | Select-Object DisplayName,EstimatedSize,InstallDate,UninstallString | ConvertTo-Csv -NoTypeInformation`
	out, err := exec.Command("powershell", "-NoProfile", "-Command", ps).Output()
	if err != nil {
		return nil
	}
	r := csv.NewReader(strings.NewReader(string(out)))
	rows, err := r.ReadAll()
	if err != nil || len(rows) < 2 {
		return nil
	}
	var res []Unused
	for _, row := range rows[1:] {
		if len(row) < 4 {
			continue
		}
		name, sizeKB, date, uninst := row[0], row[1], row[2], row[3]
		kb, _ := strconv.ParseInt(sizeKB, 10, 64)
		days := -1
		if t, err := time.Parse("20060102", date); err == nil {
			days = int(time.Since(t).Hours() / 24)
		}
		if days >= 180 {
			res = append(res, Unused{
				Name:   name,
				Reason: fmt.Sprintf("programa grande instalado ha %d dias; se nao usa mais, desinstala", days),
				Size:   kb * 1024,
				Uninst: uninst,
			})
		}
	}
	return res
}
