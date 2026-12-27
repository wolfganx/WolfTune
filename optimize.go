package main

// Otimização (primeira leva): só itens seguros e reversíveis, tudo via
// PowerShell (runPS, que registra o comando no log de transparência).
// Antes de aplicar, o estado anterior EXATO é guardado (memória +
// wolftune-estado.json ao lado do .exe) e um ponto de restauração é
// criado; desfazer restaura o valor anterior, inclusive apagando um
// valor de registro que não existia antes.
//
// O campo "state" de cada item descreve a coisa nomeada no título:
// telemetria/widgets/sugestões/apps em segundo plano "desligado" = a
// função está desligada; efeitos visuais/energia "ligado" = o modo
// desempenho/alto desempenho está ativo. Item que não se aplica à
// versão do Windows continua na lista com state "nao-se-aplica" e um
// campo "note" explicando; aplicar esse item é recusado.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- definições dos itens ----------

type optRegSpec struct {
	Path     string // caminho PowerShell, ex.: HKCU:\Software\...
	Name     string
	ApplyInt int64 // valor gravado ao aplicar a otimização
}

type optItemDef struct {
	ID        string
	Title     string
	What      string
	Change    string
	Risk      string // "baixo" ou "médio"
	AppliesTo string // "10 e 11", "só 11" ou "só 10"
	Reg       []optRegSpec
}

const optHighPerfGUID = "8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c"

func optItems() []optItemDef {
	cdm := `HKCU:\Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`
	return []optItemDef{
		{
			ID:    "telemetria",
			Title: "Telemetria do Windows",
			What:  "O Windows coleta dados de diagnóstico e de uso e envia pra Microsoft.",
			Change: "Desliga essa coleta (AllowTelemetry = 0). Pode reduzir um pouco de " +
				"atividade em segundo plano; alguns diagnósticos do Windows ficam limitados. " +
				"Não desativa antivírus nem atualizações. Precisa abrir o WolfTune como administrador.",
			Risk:      "médio",
			AppliesTo: "10 e 11",
			Reg: []optRegSpec{
				{Path: `HKLM:\SOFTWARE\Policies\Microsoft\Windows\DataCollection`, Name: "AllowTelemetry", ApplyInt: 0},
			},
		},
		{
			ID:    "efeitos-visuais",
			Title: "Efeitos visuais no modo desempenho",
			What:  "Animações, sombras e transparências das janelas e menus.",
			Change: "Troca os efeitos visuais pro modo desempenho: visual mais simples, " +
				"janelas e menus respondem de forma mais leve, principalmente em PC fraco. " +
				"Pode precisar sair e entrar de novo no Windows pra valer por completo.",
			Risk:      "baixo",
			AppliesTo: "10 e 11",
			Reg: []optRegSpec{
				{Path: `HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\VisualEffects`, Name: "VisualFXSetting", ApplyInt: 2},
			},
		},
		{
			ID:    "energia",
			Title: "Plano de energia de alto desempenho",
			What:  "O plano de energia decide o quanto o processador pode acelerar.",
			Change: "Ativa o plano de alto desempenho: o processador fica mais pronto pra " +
				"trabalhar, mas pode gastar mais energia, esquentar mais e, em notebook, " +
				"a bateria dura menos.",
			Risk:      "médio",
			AppliesTo: "10 e 11",
		},
		{
			ID:    "segundo-plano",
			Title: "Apps em segundo plano",
			What:  "Apps da Loja do Windows que continuam rodando mesmo fechados.",
			Change: "Impede esses apps de rodarem em segundo plano. Alguns avisos e " +
				"notificações podem só chegar quando você abrir o app.",
			Risk:      "médio",
			AppliesTo: "só 10",
			Reg: []optRegSpec{
				{Path: `HKCU:\Software\Microsoft\Windows\CurrentVersion\BackgroundAccessApplications`, Name: "GlobalUserDisabled", ApplyInt: 1},
			},
		},
		{
			ID:    "widgets",
			Title: "Widgets e notícias da barra de tarefas",
			What:  "O painel de notícias, clima e widgets da barra de tarefas do Windows 11.",
			Change: "Some o botão de notícias/clima da barra de tarefas e ele para de " +
				"carregar conteúdo. Nada mais muda. Pode precisar sair e entrar de novo " +
				"no Windows pra sumir de vez.",
			Risk:      "baixo",
			AppliesTo: "só 11",
			Reg: []optRegSpec{
				{Path: `HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarDa", ApplyInt: 0},
			},
		},
		{
			ID:    "sugestoes",
			Title: "Sugestões e dicas do Windows",
			What:  "Dicas, sugestões de apps e conteúdo sugerido nas Configurações e no Iniciar.",
			Change: "Param as dicas e sugestões do Windows. Não remove nenhum programa " +
				"e não muda suas configurações de verdade.",
			Risk:      "baixo",
			AppliesTo: "10 e 11",
			Reg: []optRegSpec{
				{Path: cdm, Name: "SubscribedContent-338393Enabled", ApplyInt: 0},
				{Path: cdm, Name: "SubscribedContent-338387Enabled", ApplyInt: 0},
				{Path: cdm, Name: "SubscribedContent-338388Enabled", ApplyInt: 0},
				{Path: cdm, Name: "SubscribedContent-338389Enabled", ApplyInt: 0},
				{Path: cdm, Name: "SubscribedContent-338390Enabled", ApplyInt: 0},
				{Path: cdm, Name: "SubscribedContent-353698Enabled", ApplyInt: 0},
				{Path: cdm, Name: "SystemPaneSuggestionsEnabled", ApplyInt: 0},
			},
		},
	}
}

func optItemByID(id string) (optItemDef, bool) {
	for _, it := range optItems() {
		if it.ID == id {
			return it, true
		}
	}
	return optItemDef{}, false
}

// optWindowsVersion: função pura build -> versão.
func optWindowsVersion(build int) string {
	switch {
	case build >= 22000:
		return "11"
	case build >= 10240:
		return "10"
	default:
		return "desconhecido"
	}
}

// optApplicable: função pura de aplicabilidade. Item "10 e 11" vale
// mesmo se a versão não foi confirmada; item de uma versão só exige
// a versão exata.
func optApplicable(it optItemDef, windows string) bool {
	switch it.AppliesTo {
	case "só 11":
		return windows == "11"
	case "só 10":
		return windows == "10"
	default:
		return true
	}
}

func optNotApplicableNote(it optItemDef, windows string) string {
	if windows == "desconhecido" {
		return "Não deu pra confirmar a versão do Windows, então este item (" + it.AppliesTo + ") fica bloqueado por segurança."
	}
	return "Este item é " + it.AppliesTo + " e o seu Windows é " + windows + ", então não se aplica aqui."
}

// ---------- estado anterior guardado (desfazer exato) ----------

type optSavedValue struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Present bool   `json:"present"` // false = o valor não existia antes
	Kind    string `json:"kind,omitempty"`
	Int     int64  `json:"int,omitempty"`
	Str     string `json:"str,omitempty"`
}

type optSavedEntry struct {
	ID              string          `json:"id"`
	Title           string          `json:"title,omitempty"`
	AppliedAt       string          `json:"appliedAt,omitempty"`
	PreviousPresent bool            `json:"previousPresent"`
	PreviousInt     *int64          `json:"previousInt,omitempty"`
	PreviousString  string          `json:"previousString,omitempty"`
	Values          []optSavedValue `json:"values,omitempty"`
	UndoCommand     string          `json:"undoCommand,omitempty"`
}

type optSavedState struct {
	Version int                      `json:"version"`
	Entries map[string]optSavedEntry `json:"entries"`
}

func optEmptyState() optSavedState {
	return optSavedState{Version: 1, Entries: map[string]optSavedEntry{}}
}

// optSaveState grava o estado em JSON no caminho dado (testável).
func optSaveState(path string, st optSavedState) error {
	if st.Entries == nil {
		st.Entries = map[string]optSavedEntry{}
	}
	if st.Version == 0 {
		st.Version = 1
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// optLoadState lê o estado; arquivo inexistente = estado vazio, sem erro.
func optLoadState(path string) (optSavedState, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return optEmptyState(), nil
	}
	if err != nil {
		return optEmptyState(), err
	}
	st := optEmptyState()
	if err := json.Unmarshal(data, &st); err != nil {
		return optEmptyState(), err
	}
	if st.Entries == nil {
		st.Entries = map[string]optSavedEntry{}
	}
	return st, nil
}

func optStateFilePath() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		return filepath.Join(filepath.Dir(exe), "wolftune-estado.json")
	}
	return "wolftune-estado.json"
}

var (
	optMu           sync.Mutex
	optMem          *optSavedState
	optRestoreOK    bool // já há ponto de restauração criado nesta sessão
	optRestoreTried bool
)

func optMemLocked() *optSavedState {
	if optMem == nil {
		st, err := optLoadState(optStateFilePath())
		if err != nil {
			logReport("Otimização: não consegui ler wolftune-estado.json (" + err.Error() + "); começando sem estados guardados.")
			st = optEmptyState()
		}
		optMem = &st
	}
	return optMem
}

func optEntry(id string) (optSavedEntry, bool) {
	optMu.Lock()
	defer optMu.Unlock()
	e, ok := optMemLocked().Entries[id]
	return e, ok
}

// optPutEntry guarda em memória e no arquivo ao lado do .exe.
func optPutEntry(e optSavedEntry) error {
	optMu.Lock()
	defer optMu.Unlock()
	optMemLocked().Entries[e.ID] = e
	return optSaveState(optStateFilePath(), *optMemLocked())
}

func optDeleteEntry(id string) error {
	optMu.Lock()
	defer optMu.Unlock()
	delete(optMemLocked().Entries, id)
	return optSaveState(optStateFilePath(), *optMemLocked())
}

// ---------- comandos PowerShell puros (aplicar/desfazer) ----------

func optApplyCommand(id string) (string, bool) {
	it, ok := optItemByID(id)
	if !ok {
		return "", false
	}
	if id == "energia" {
		return "$ErrorActionPreference='Stop'; $g=" + psQuote(optHighPerfGUID) +
			"; powercfg /setactive $g | Out-Null" +
			"; if ($LASTEXITCODE -ne 0) { $out = powercfg /duplicatescheme $g" +
			"; $m = [regex]::Match(($out -join ' '), '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}')" +
			"; if ($m.Success) { powercfg /setactive $m.Value | Out-Null } }" +
			"; if ($LASTEXITCODE -ne 0) { throw 'Não consegui ativar o plano de alto desempenho.' }", true
	}
	var parts []string
	parts = append(parts, "$ErrorActionPreference='Stop'")
	for _, s := range it.Reg {
		parts = append(parts,
			"New-Item -Path "+psQuote(s.Path)+" -Force | Out-Null",
			"New-ItemProperty -Path "+psQuote(s.Path)+" -Name "+psQuote(s.Name)+
				" -Value "+strconv.FormatInt(s.ApplyInt, 10)+" -PropertyType DWord -Force | Out-Null")
	}
	return strings.Join(parts, "; "), true
}

var optGUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// optUndoCommand monta o desfazer a partir do estado anterior guardado:
// valor que existia volta ao número/texto exato; valor que não existia
// é apagado do registro.
func optUndoCommand(id string, prev optSavedEntry) (string, bool) {
	it, ok := optItemByID(id)
	if !ok {
		return "", false
	}
	if id == "energia" {
		if !optGUIDRe.MatchString(prev.PreviousString) {
			return "", false
		}
		return "$ErrorActionPreference='Stop'; powercfg /setactive " + psQuote(prev.PreviousString) +
			" | Out-Null; if ($LASTEXITCODE -ne 0) { throw 'Não consegui voltar pro plano de energia anterior.' }", true
	}
	byName := map[string]optSavedValue{}
	for _, v := range prev.Values {
		byName[v.Name] = v
	}
	var parts []string
	parts = append(parts, "$ErrorActionPreference='Stop'")
	for _, s := range it.Reg {
		v, found := byName[s.Name]
		if !found && len(it.Reg) == 1 {
			// entrada simples: usa o valor anterior do topo
			v = optSavedValue{Path: s.Path, Name: s.Name, Present: prev.PreviousPresent, Str: prev.PreviousString}
			if prev.PreviousInt != nil {
				v.Int = *prev.PreviousInt
				v.Kind = "Int32"
			}
			found = true
		}
		if !found {
			return "", false
		}
		if !v.Present {
			parts = append(parts, "Remove-ItemProperty -Path "+psQuote(s.Path)+
				" -Name "+psQuote(s.Name)+" -ErrorAction SilentlyContinue")
		} else if v.Kind == "String" {
			parts = append(parts, "New-Item -Path "+psQuote(s.Path)+" -Force | Out-Null",
				"New-ItemProperty -Path "+psQuote(s.Path)+" -Name "+psQuote(s.Name)+
					" -Value "+psQuote(v.Str)+" -PropertyType String -Force | Out-Null")
		} else {
			parts = append(parts, "New-Item -Path "+psQuote(s.Path)+" -Force | Out-Null",
				"New-ItemProperty -Path "+psQuote(s.Path)+" -Name "+psQuote(s.Name)+
					" -Value "+strconv.FormatInt(v.Int, 10)+" -PropertyType DWord -Force | Out-Null")
		}
	}
	return strings.Join(parts, "; "), true
}

// ---------- leitura do sistema ----------

const (
	optSrcRunHKCU    = "Registro (seu usuário)"
	optSrcRunHKLM    = "Registro (todos os usuários)"
	optSrcFolderUser = "Pasta Inicializar (seu usuário)"
	optSrcFolderAll  = "Pasta Inicializar (todos os usuários)"
)

type optStartupJSON struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Source  string `json:"source"`
	Enabled bool   `json:"enabled"`
}

type optReadResult struct {
	Build            int
	Values           map[string]optSavedValue // chave: id|nome
	EnergyGUID       string
	EnergyName       string
	RestoreAvailable bool
	RestoreDetail    string
	Startup          []optStartupJSON
}

// optReadCommand: um script só lê build, valores dos itens, plano de
// energia ativo, ponto de restauração e programas de inicialização.
func optReadCommand() string {
	var specs []string
	for _, it := range optItems() {
		for _, s := range it.Reg {
			specs = append(specs, "@{id="+psQuote(it.ID)+";path="+psQuote(s.Path)+";name="+psQuote(s.Name)+"}")
		}
	}
	lines := []string{
		`$ErrorActionPreference='SilentlyContinue'`,
		`$build=0; try { $build=[int](Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion').CurrentBuild } catch {}`,
		`if ($build -eq 0) { $build=[Environment]::OSVersion.Version.Build }`,
		`"BUILD=$build"`,
		`$specs=@(` + strings.Join(specs, ",") + `)`,
		`foreach ($s in $specs) { $present=0; $kind=''; $val=''; $p=Get-ItemProperty -Path $s.path -Name $s.name -ErrorAction SilentlyContinue; if ($null -ne $p) { $prop=$p.PSObject.Properties[$s.name]; if ($null -ne $prop) { $present=1; $v=$prop.Value; $kind=$v.GetType().Name; $val=[string]$v } }; "VAL|$($s.id)|$($s.name)|$present|$kind|$val" }`,
		`$scheme = powercfg /getactivescheme; "ENERGIA=$scheme"`,
		`try { $rps=@(Get-ComputerRestorePoint -ErrorAction Stop); if ($rps.Count -gt 0) { $last=$rps[-1]; "RESTORE=sim|Último ponto: $($last.Description) em $($last.CreationTime)" } else { "RESTORE=sim|Nenhum ponto ainda, mas dá pra criar um antes de mexer." } } catch { "RESTORE=nao|A proteção do sistema parece desligada ou precisa de administrador." }`,
		`$startup=@()`,
		`function optAddStartup($name,$command,$source,$enabled) { $script:startup += [ordered]@{name=[string]$name;command=[string]$command;source=[string]$source;enabled=[bool]$enabled} }`,
		`$runs=@(@{path='HKCU:\Software\Microsoft\Windows\CurrentVersion\Run';source=` + psQuote(optSrcRunHKCU) + `;backup='HKCU:\Software\WolfTune\StartupBackup\RunHKCU'},@{path='HKLM:\Software\Microsoft\Windows\CurrentVersion\Run';source=` + psQuote(optSrcRunHKLM) + `;backup='HKCU:\Software\WolfTune\StartupBackup\RunHKLM'})`,
		`foreach ($r in $runs) { $p=Get-ItemProperty -Path $r.path -ErrorAction SilentlyContinue; if ($p) { foreach ($prop in $p.PSObject.Properties) { if ($prop.Name -notlike 'PS*') { optAddStartup $prop.Name $prop.Value $r.source $true } } }; $b=Get-ItemProperty -Path $r.backup -ErrorAction SilentlyContinue; if ($b) { foreach ($prop in $b.PSObject.Properties) { if ($prop.Name -notlike 'PS*') { optAddStartup $prop.Name $prop.Value $r.source $false } } } }`,
		`$folders=@(@{path=[Environment]::GetFolderPath('Startup');source=` + psQuote(optSrcFolderUser) + `},@{path=[Environment]::GetFolderPath('CommonStartup');source=` + psQuote(optSrcFolderAll) + `})`,
		`foreach ($f in $folders) { if ($f.path -and (Test-Path -LiteralPath $f.path)) { Get-ChildItem -LiteralPath $f.path -File | Where-Object { $_.Name -ne 'desktop.ini' } | ForEach-Object { if ($_.Name -like '*.wolftune-off') { optAddStartup ($_.Name -replace '\.wolftune-off$','') $_.FullName $f.source $false } else { optAddStartup $_.Name $_.FullName $f.source $true } } } }`,
		`"STARTUP=" + (ConvertTo-Json -InputObject @($startup) -Compress -Depth 3)`,
	}
	return strings.Join(lines, "\n")
}

var optGUIDFindRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// optParseReadOutput: parser puro da saída de optReadCommand.
func optParseReadOutput(out string) optReadResult {
	res := optReadResult{Values: map[string]optSavedValue{}, Startup: []optStartupJSON{}}
	paths := map[string]string{} // id|nome -> caminho
	for _, it := range optItems() {
		for _, s := range it.Reg {
			paths[it.ID+"|"+s.Name] = s.Path
		}
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "BUILD="):
			res.Build, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "BUILD=")))
		case strings.HasPrefix(line, "VAL|"):
			f := strings.SplitN(line, "|", 6)
			if len(f) < 6 {
				continue
			}
			v := optSavedValue{Path: paths[f[1]+"|"+f[2]], Name: f[2],
				Present: f[3] == "1", Kind: f[4], Str: f[5]}
			if v.Present && v.Kind != "String" {
				v.Int, _ = strconv.ParseInt(strings.TrimSpace(f[5]), 10, 64)
			}
			res.Values[f[1]+"|"+f[2]] = v
		case strings.HasPrefix(line, "ENERGIA="):
			rest := strings.TrimPrefix(line, "ENERGIA=")
			res.EnergyGUID = strings.ToLower(optGUIDFindRe.FindString(rest))
			if i := strings.Index(rest, "("); i >= 0 {
				if j := strings.LastIndex(rest, ")"); j > i {
					res.EnergyName = strings.TrimSpace(rest[i+1 : j])
				}
			}
		case strings.HasPrefix(line, "RESTORE="):
			rest := strings.TrimPrefix(line, "RESTORE=")
			if strings.HasPrefix(rest, "sim|") {
				res.RestoreAvailable = true
				res.RestoreDetail = strings.TrimPrefix(rest, "sim|")
			} else {
				res.RestoreAvailable = false
				res.RestoreDetail = strings.TrimPrefix(rest, "nao|")
			}
		case strings.HasPrefix(line, "STARTUP="):
			raw := strings.TrimSpace(strings.TrimPrefix(line, "STARTUP="))
			if raw != "" && raw != "null" {
				var list []optStartupJSON
				if err := json.Unmarshal([]byte(raw), &list); err == nil && list != nil {
					res.Startup = list
				}
			}
		}
	}
	return res
}

func optReadSystem() (optReadResult, error) {
	out, err := runPS(optReadCommand(), 30*time.Second)
	return optParseReadOutput(out), err
}

// optItemState traduz o valor lido pro estado exibido (ver topo do arquivo).
func optItemState(it optItemDef, read optReadResult, readOK bool) string {
	if !readOK {
		return "desconhecido"
	}
	if it.ID == "energia" {
		if read.EnergyGUID == "" {
			return "desconhecido"
		}
		name := strings.ToLower(read.EnergyName)
		if read.EnergyGUID == optHighPerfGUID ||
			strings.Contains(name, "alto desempenho") ||
			strings.Contains(name, "high performance") ||
			strings.Contains(name, "desempenho máximo") ||
			strings.Contains(name, "ultimate performance") {
			return "ligado"
		}
		return "desligado"
	}
	if len(it.Reg) == 0 {
		return "desconhecido"
	}
	v, ok := read.Values[it.ID+"|"+it.Reg[0].Name]
	if !ok {
		return "desconhecido"
	}
	// sem valor no registro = padrão do Windows
	switch it.ID {
	case "telemetria": // padrão: ligado; 0 = desligado
		if v.Present && v.Int == 0 {
			return "desligado"
		}
		return "ligado"
	case "efeitos-visuais": // ligado = modo desempenho (2); padrão 0
		if v.Present && v.Int == 2 {
			return "ligado"
		}
		return "desligado"
	case "segundo-plano": // GlobalUserDisabled=1 = desligado; padrão ligado
		if v.Present && v.Int == 1 {
			return "desligado"
		}
		return "ligado"
	case "widgets": // TaskbarDa=0 = desligado; padrão ligado
		if v.Present && v.Int == 0 {
			return "desligado"
		}
		return "ligado"
	case "sugestoes": // 338393=0 = desligado; padrão ligado
		if v.Present && v.Int == 0 {
			return "desligado"
		}
		return "ligado"
	}
	return "desconhecido"
}

// ---------- ponto de restauração ----------

func optRestorePointCommand() string {
	return "$ErrorActionPreference='Stop'; Enable-ComputerRestore -Drive $env:SystemDrive; " +
		"Checkpoint-Computer -Description 'Antes do WolfTune' -RestorePointType 'MODIFY_SETTINGS'"
}

// optCreateRestorePoint devolve (detalhe simples, ok). O erro comum de
// "já criado nas últimas 24h" conta como ok: já existe proteção recente.
func optCreateRestorePoint() (string, bool) {
	out, err := runPS(optRestorePointCommand(), 120*time.Second)
	optMu.Lock()
	optRestoreTried = true
	if err == nil {
		optRestoreOK = true
	}
	optMu.Unlock()
	if err == nil {
		return "Ponto de restauração criado ('Antes do WolfTune').", true
	}
	blob := strings.ToLower(out + " " + err.Error())
	if strings.Contains(blob, "1440") || strings.Contains(blob, "already been created") ||
		strings.Contains(blob, "já foi criado") || strings.Contains(blob, "ja foi criado") {
		optMu.Lock()
		optRestoreOK = true
		optMu.Unlock()
		return "Já existe um ponto de restauração criado nas últimas 24 horas, então ele serve de proteção.", true
	}
	if !isAdmin() {
		return "Precisa abrir o WolfTune como administrador pra criar o ponto de restauração.", false
	}
	return "Não consegui criar o ponto de restauração: " + err.Error() +
		" (a proteção do sistema pode estar desligada nas Configurações).", false
}

// ---------- inicialização com o Windows ----------

// optStartupKind aceita o rótulo exibido ou um token curto.
func optStartupKind(source string) (string, bool) {
	switch source {
	case optSrcRunHKCU, "run-hkcu":
		return "run-hkcu", true
	case optSrcRunHKLM, "run-hklm":
		return "run-hklm", true
	case optSrcFolderUser, "pasta-usuario":
		return "pasta-usuario", true
	case optSrcFolderAll, "pasta-todos":
		return "pasta-todos", true
	}
	return "", false
}

func optStartupRunPaths(kind string) (runPath, backupPath string, ok bool) {
	switch kind {
	case "run-hkcu":
		return `HKCU:\Software\Microsoft\Windows\CurrentVersion\Run`,
			`HKCU:\Software\WolfTune\StartupBackup\RunHKCU`, true
	case "run-hklm":
		return `HKLM:\Software\Microsoft\Windows\CurrentVersion\Run`,
			`HKCU:\Software\WolfTune\StartupBackup\RunHKLM`, true
	}
	return "", "", false
}

// Desligar Run = mover o valor pra chave de backup do WolfTune;
// religar = mover de volta. Pasta Startup = renomear com .wolftune-off.
func optStartupToggleCommand(kind, name, path string, enabled bool) (string, bool) {
	if runPath, backupPath, isRun := optStartupRunPaths(kind); isRun {
		if !enabled {
			return "$ErrorActionPreference='Stop'; $p=Get-ItemProperty -Path " + psQuote(runPath) +
				" -Name " + psQuote(name) + "; $v=$p.PSObject.Properties[" + psQuote(name) + "].Value" +
				"; New-Item -Path " + psQuote(backupPath) + " -Force | Out-Null" +
				"; New-ItemProperty -Path " + psQuote(backupPath) + " -Name " + psQuote(name) +
				" -Value $v -PropertyType String -Force | Out-Null" +
				"; Remove-ItemProperty -Path " + psQuote(runPath) + " -Name " + psQuote(name), true
		}
		return "$ErrorActionPreference='Stop'; $p=Get-ItemProperty -Path " + psQuote(backupPath) +
			" -Name " + psQuote(name) + "; $v=$p.PSObject.Properties[" + psQuote(name) + "].Value" +
			"; New-Item -Path " + psQuote(runPath) + " -Force | Out-Null" +
			"; New-ItemProperty -Path " + psQuote(runPath) + " -Name " + psQuote(name) +
			" -Value $v -PropertyType String -Force | Out-Null" +
			"; Remove-ItemProperty -Path " + psQuote(backupPath) + " -Name " + psQuote(name), true
	}
	if kind == "pasta-usuario" || kind == "pasta-todos" {
		if path == "" || name == "" {
			return "", false
		}
		if !enabled {
			return "$ErrorActionPreference='Stop'; Rename-Item -LiteralPath " + psQuote(path) +
				" -NewName " + psQuote(name+".wolftune-off"), true
		}
		return "$ErrorActionPreference='Stop'; Rename-Item -LiteralPath " + psQuote(path) +
			" -NewName " + psQuote(name), true
	}
	return "", false
}

func optStartupEntryID(kind, name string) string {
	return "startup:" + kind + "|" + strings.ToLower(name)
}

// ---------- HTTP ----------

type optItemJSON struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	What      string `json:"what"`
	Change    string `json:"change"`
	Risk      string `json:"risk"`
	State     string `json:"state"`
	Applied   bool   `json:"applied"`
	AppliesTo string `json:"appliesTo"`
	Note      string `json:"note,omitempty"`
}

func optWriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func optFail(w http.ResponseWriter, detail string) {
	optWriteJSON(w, map[string]any{"ok": false, "error": detail, "detail": detail})
}

func registerOptimize(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/opt/state", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			http.Error(w, "metodo", 405)
			return
		}
		read, err := optReadSystem()
		readOK := err == nil
		windows := optWindowsVersion(read.Build)
		restore := map[string]any{"available": read.RestoreAvailable, "detail": read.RestoreDetail}
		if !readOK {
			restore = map[string]any{"available": false,
				"detail": "Não consegui ler o sistema agora: " + err.Error()}
		} else if read.RestoreDetail == "" {
			restore["detail"] = "Não consegui confirmar a proteção do sistema."
		}
		items := []optItemJSON{}
		for _, it := range optItems() {
			_, applied := optEntry(it.ID)
			row := optItemJSON{ID: it.ID, Title: it.Title, What: it.What, Change: it.Change,
				Risk: it.Risk, State: optItemState(it, read, readOK),
				Applied: applied, AppliesTo: it.AppliesTo}
			if readOK && !optApplicable(it, windows) {
				row.State = "nao-se-aplica"
				row.Note = optNotApplicableNote(it, windows)
			}
			items = append(items, row)
		}
		startup := read.Startup
		if startup == nil {
			startup = []optStartupJSON{}
		}
		optWriteJSON(w, map[string]any{
			"windows": windows, "build": read.Build,
			"restorePoint": restore, "items": items, "startup": startup,
		})
	}))

	mux.HandleFunc("/api/opt/restorepoint", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		detail, ok := optCreateRestorePoint()
		recordEvent("Otimização", "Ponto de restauração", detail)
		optWriteJSON(w, map[string]any{"ok": ok, "detail": detail, "command": optRestorePointCommand()})
	}))

	mux.HandleFunc("/api/opt/apply", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.ID == "" {
			optFail(w, "Faltou dizer qual otimização aplicar.")
			return
		}
		it, known := optItemByID(body.ID)
		if !known {
			optFail(w, "Otimização desconhecida: "+body.ID)
			return
		}
		read, err := optReadSystem()
		if err != nil {
			optFail(w, "Não consegui ler o estado atual do Windows ("+err.Error()+"), então não mexi em nada.")
			return
		}
		windows := optWindowsVersion(read.Build)
		if !optApplicable(it, windows) {
			optFail(w, optNotApplicableNote(it, windows))
			return
		}
		if it.ID == "telemetria" && !isAdmin() {
			optFail(w, "Pra mexer na telemetria precisa abrir o WolfTune como administrador. Não apliquei nada.")
			return
		}
		// estado anterior exato, antes de qualquer mudança
		entry, already := optEntry(it.ID)
		if !already {
			entry = optSavedEntry{ID: it.ID, Title: it.Title,
				AppliedAt: time.Now().Format(time.RFC3339)}
			if it.ID == "energia" {
				if !optGUIDRe.MatchString(read.EnergyGUID) {
					optFail(w, "Não consegui descobrir o plano de energia atual, então não mexi em nada.")
					return
				}
				entry.PreviousPresent = true
				entry.PreviousString = read.EnergyGUID
			} else {
				for _, s := range it.Reg {
					v, found := read.Values[it.ID+"|"+s.Name]
					if !found {
						optFail(w, "Não consegui ler o valor atual de "+s.Name+", então não mexi em nada.")
						return
					}
					entry.Values = append(entry.Values, v)
				}
				first := entry.Values[0]
				entry.PreviousPresent = first.Present
				if first.Present && first.Kind != "String" {
					n := first.Int
					entry.PreviousInt = &n
				}
				entry.PreviousString = first.Str
			}
			undo, ok := optUndoCommand(it.ID, entry)
			if !ok {
				optFail(w, "Não consegui montar o caminho de volta, então não mexi em nada.")
				return
			}
			entry.UndoCommand = undo
		}
		// ponto de restauração automático na primeira otimização da
		// sessão (e de novo antes de item de risco médio, se ainda não houver)
		warning, restoreDetail := "", ""
		optMu.Lock()
		needRestore := !optRestoreOK && (!optRestoreTried || it.Risk == "médio")
		optMu.Unlock()
		if needRestore {
			detail, ok := optCreateRestorePoint()
			restoreDetail = detail
			recordEvent("Otimização", "Ponto de restauração (automático)", detail)
			if !ok {
				if it.Risk == "médio" {
					optFail(w, detail+" Como este item é de risco médio, não apliquei nada sem o ponto de restauração.")
					return
				}
				warning = "Aviso: " + detail + " Este item é de risco baixo e dá pra desfazer, então segui mesmo assim."
			}
		}
		saveWarn := ""
		if !already {
			if err := optPutEntry(entry); err != nil {
				saveWarn = "Não consegui gravar wolftune-estado.json (" + err.Error() +
					"); o desfazer vale só enquanto o WolfTune ficar aberto."
			}
		}
		cmd, _ := optApplyCommand(it.ID)
		if _, err := runPS(cmd, 30*time.Second); err != nil {
			if !already {
				optDeleteEntry(it.ID)
			}
			recordEvent("Otimização", "Falhou ao aplicar: "+it.Title, err.Error())
			optFail(w, "Não consegui aplicar: "+err.Error())
			return
		}
		detail := "Aplicado: " + it.Title + ". Dá pra desfazer quando quiser."
		if already {
			detail = it.Title + " já estava aplicado pelo WolfTune; mantive o estado anterior original pra desfazer."
		}
		recordEvent("Otimização", "Aplicou: "+it.Title, detail)
		resp := map[string]any{"ok": true, "detail": detail, "command": cmd}
		if warning != "" {
			resp["warning"] = warning
		}
		if saveWarn != "" {
			resp["warning"] = strings.TrimSpace(warning + " " + saveWarn)
		}
		if restoreDetail != "" {
			resp["restorePoint"] = restoreDetail
		}
		optWriteJSON(w, resp)
	}))

	mux.HandleFunc("/api/opt/undo", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.ID == "" {
			optFail(w, "Faltou dizer qual otimização desfazer.")
			return
		}
		it, known := optItemByID(body.ID)
		if !known {
			optFail(w, "Otimização desconhecida: "+body.ID)
			return
		}
		entry, found := optEntry(it.ID)
		if !found {
			optFail(w, "Nada pra desfazer: o WolfTune não guardou estado anterior pra "+it.Title+".")
			return
		}
		// regenera o comando do estado estruturado guardado (o campo
		// UndoCommand fica no arquivo como registro do que será feito)
		cmd, ok := optUndoCommand(it.ID, entry)
		if !ok {
			optFail(w, "O estado guardado está incompleto, então não mexi em nada.")
			return
		}
		if _, err := runPS(cmd, 30*time.Second); err != nil {
			recordEvent("Otimização", "Falhou ao desfazer: "+it.Title, err.Error())
			optFail(w, "Não consegui desfazer: "+err.Error())
			return
		}
		saveWarn := ""
		if err := optDeleteEntry(it.ID); err != nil {
			saveWarn = " (não consegui atualizar wolftune-estado.json: " + err.Error() + ")"
		}
		detail := "Desfeito: " + it.Title + " voltou exatamente como estava antes." + saveWarn
		recordEvent("Otimização", "Desfez: "+it.Title, detail)
		optWriteJSON(w, map[string]any{"ok": true, "detail": detail, "command": cmd})
	}))

	mux.HandleFunc("/api/opt/startup", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "metodo", 405)
			return
		}
		var body struct {
			Name    string `json:"name"`
			Source  string `json:"source"`
			Enabled bool   `json:"enabled"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == "" || body.Source == "" {
			optFail(w, "Faltou dizer qual programa de inicialização mexer.")
			return
		}
		kind, known := optStartupKind(body.Source)
		if !known {
			optFail(w, "Origem de inicialização desconhecida: "+body.Source)
			return
		}
		read, err := optReadSystem()
		if err != nil {
			optFail(w, "Não consegui ler os programas de inicialização ("+err.Error()+"), então não mexi em nada.")
			return
		}
		var found *optStartupJSON
		for i := range read.Startup {
			if strings.EqualFold(read.Startup[i].Name, body.Name) &&
				read.Startup[i].Source == body.Source {
				found = &read.Startup[i]
				break
			}
			// aceita também o token curto como source
			if k2, ok2 := optStartupKind(read.Startup[i].Source); ok2 && k2 == kind &&
				strings.EqualFold(read.Startup[i].Name, body.Name) {
				found = &read.Startup[i]
				break
			}
		}
		if found == nil {
			optFail(w, "Não achei '"+body.Name+"' nessa origem de inicialização. Não mexi em nada.")
			return
		}
		if found.Enabled == body.Enabled {
			estado := "desligado"
			if body.Enabled {
				estado = "ligado"
			}
			optWriteJSON(w, map[string]any{"ok": true, "command": "",
				"detail": found.Name + " já estava " + estado + " na inicialização."})
			return
		}
		cmd, ok := optStartupToggleCommand(kind, found.Name, found.Command, body.Enabled)
		if !ok {
			optFail(w, "Não consegui montar o comando pra esse item. Não mexi em nada.")
			return
		}
		entryID := optStartupEntryID(kind, found.Name)
		previous, hadPrevious := optEntry(entryID)
		if !body.Enabled {
			entry := optSavedEntry{ID: entryID, Title: "Inicialização: " + found.Name,
				AppliedAt:       time.Now().Format(time.RFC3339),
				PreviousPresent: true, PreviousString: found.Command, UndoCommand: cmd}
			if err := optPutEntry(entry); err != nil {
				logReport("Otimização: não consegui gravar estado de inicialização: " + err.Error())
			}
		}
		if _, err := runPS(cmd, 30*time.Second); err != nil {
			if !body.Enabled {
				if hadPrevious {
					optPutEntry(previous)
				} else {
					optDeleteEntry(entryID)
				}
			}
			recordEvent("Otimização", "Falhou na inicialização: "+found.Name, err.Error())
			optFail(w, "Não consegui mudar a inicialização de "+found.Name+": "+err.Error())
			return
		}
		if body.Enabled {
			optDeleteEntry(entryID)
		}
		detail := found.Name + " não vai mais iniciar com o Windows. Dá pra religar aqui mesmo."
		if body.Enabled {
			detail = found.Name + " voltou a iniciar com o Windows."
		}
		recordEvent("Otimização", "Inicialização: "+found.Name, detail)
		optWriteJSON(w, map[string]any{"ok": true, "detail": detail, "command": cmd})
	}))
}
