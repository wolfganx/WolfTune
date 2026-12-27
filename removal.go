package main

// Remoção guiada de itens suspeitos da Varredura (pedido do dono do projeto,
// 2026-12-27): a varredura continua somente leitura; remover é um passo
// separado e sempre guiado:
//   - NADA vem pré-marcado; item OK nem caixa tem.
//   - Antes de remover, tela de confirmação lista exatamente o que foi
//     marcado e o que vai acontecer; sem confirmação explícita, nada roda.
//   - Ponto de restauração antes; se falhar, só continua com confirmação
//     extra pra seguir sem ele.
//   - Arquivo suspeito nunca é apagado direto: vai pra quarentena, com
//     caminho original, data e hash registrados, e botão Restaurar.
//   - Inicialização/serviço/acesso remoto guardam o estado anterior pra
//     desfazer. Processo encerrado não volta sozinho (avisado antes).
//   - Conta desconhecida e aparelho na rede NÃO são removidos pelo
//     WolfTune: só orientação em linguagem simples.
// Tudo via PowerShell (runPS registra o comando no log/relatório), falha
// num item não para os outros, resultado por item OK/FALHOU.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- ação removível anexada a um achado da varredura ----------

type scanAction struct {
	ID          string `json:"id,omitempty"`
	Kind        string `json:"kind"` // processo, arquivo, inicializacao, servico, remoto, orientacao
	Title       string `json:"title"`
	WhatHappens string `json:"whatHappens"`
	Warning     string `json:"warning,omitempty"` // programa conhecido que ele usa
	Known       bool   `json:"known,omitempty"`
	Removable   bool   `json:"removable"`
	Checked     bool   `json:"checked"` // sempre false: nada vem pré-marcado
	Guidance    string `json:"guidance,omitempty"`

	// carga interna (não vai pra interface; o cliente só manda o ID)
	PID         int    `json:"-"`
	Name        string `json:"-"`
	Path        string `json:"-"`
	Source      string `json:"-"`
	Target      string `json:"-"`
	ServiceName string `json:"-"`
	RemoteKind  string `json:"-"` // rdp, smb, winrm
	PrevValue   string `json:"-"`
}

// registro no servidor: a interface marca IDs, nunca manda comando/caminho.
var (
	remMu       sync.Mutex
	remRegistry = map[string]*scanAction{}
	remSeq      int
)

func registerScanAction(a *scanAction) *scanAction {
	if a == nil {
		return nil
	}
	a.Checked = false // regra inegociável: caixa sempre vazia
	remMu.Lock()
	defer remMu.Unlock()
	remSeq++
	a.ID = "rm" + strconv.Itoa(remSeq)
	cp := *a
	remRegistry[a.ID] = &cp
	if len(remRegistry) > 2000 { // não crescer sem fim em sessões longas
		for k := range remRegistry {
			if k != a.ID {
				delete(remRegistry, k)
				break
			}
		}
	}
	return a
}

func lookupScanAction(id string) (*scanAction, bool) {
	remMu.Lock()
	defer remMu.Unlock()
	a, ok := remRegistry[id]
	return a, ok
}

// withAction anexa a ação ao achado (registrando no servidor).
func (f scanFinding) withAction(a *scanAction) scanFinding {
	if a != nil {
		f.Action = registerScanAction(a)
	}
	return f
}

// ---------- programa conhecido? (aviso destacado) ----------

var knownPrograms = []string{
	"discord", "steam", "epicgames", "riot", "roblox", "spotify", "teams",
	"whatsapp", "telegram", "code.exe", "visual studio code", "brave",
	"chrome", "firefox", "opera", "anydesk", "teamviewer", "rustdesk",
	"radmin", "rvrngui", "minecraft", "tlauncher", "zoom", "slack",
	"onedrive", "dropbox", "notion", "obs", "nvidia", "amd", "realtek",
}

func isKnownProgram(name, path string) bool {
	blob := strings.ToLower(name + " " + path)
	for _, k := range knownPrograms {
		if strings.Contains(blob, k) {
			return true
		}
	}
	return false
}

const knownWarning = "⚠️ Parece programa conhecido, que você provavelmente usa " +
	"(Discord, jogo, navegador...). Programa conhecido normalmente NÃO " +
	"precisa tirar — só marque se você não reconhece ou não usa mais."

func knownFields(name, path string) (bool, string) {
	if isKnownProgram(name, path) {
		return true, knownWarning
	}
	return false, ""
}

// ---------- construtores de ação (puros, testáveis) ----------

func processoAction(p scanProc, autostartNote string) *scanAction {
	if p.PID <= 0 || p.Name == "" {
		return nil
	}
	known, warn := knownFields(p.Name, p.Path)
	what := "Encerra este programa agora (fecha ele à força). " +
		"Processo encerrado NÃO volta sozinho: se for programa teu, " +
		"é só abrir de novo depois. Não desinstala nem apaga arquivo."
	if autostartNote != "" {
		what += " " + autostartNote
	}
	return &scanAction{
		Kind: "processo", Removable: true, Known: known, Warning: warn,
		Title:       "Encerrar processo: " + p.Name,
		WhatHappens: what,
		PID:         p.PID, Name: p.Name, Path: p.Path,
	}
}

// arquivoQuarentenavel: só arquivo em lugar realmente suspeito (Temp,
// Downloads, pasta pública, script ou nome falso de sistema). AppData de
// programa conhecido não entra — quarentenar o Discord quebraria ele à toa.
func arquivoQuarentenavel(name, path string) bool {
	p := scanFirstToken(path)
	if p == "" {
		return false
	}
	n := scanNormPath(p)
	if strings.Contains(n, `\temp\`) || strings.Contains(n, `\downloads\`) ||
		strings.Contains(n, `\users\public\`) {
		return true
	}
	return scanFakeSystemName(name, p) || scanIsScriptPath(p)
}

func arquivoAction(name, path string) *scanAction {
	p := scanFirstToken(path)
	if !arquivoQuarentenavel(name, p) {
		return nil
	}
	known, warn := knownFields(name, p)
	return &scanAction{
		Kind: "arquivo", Removable: true, Known: known, Warning: warn,
		Title: "Mover arquivo pra quarentena: " + scanBaseName(p),
		WhatHappens: "Move o arquivo pra quarentena do WolfTune (NÃO apaga). " +
			"Fica registrado o caminho original, a data e o hash, e dá pra " +
			"restaurar com um clique na lista de itens removidos. Se o " +
			"programa estiver aberto, feche ele antes ou marque também o " +
			"item de encerrar o processo.",
		Name: name, Path: p,
	}
}

func inicializacaoAction(a scanAutoStart) *scanAction {
	known, warn := knownFields(a.Name+" "+scanBaseName(scanFirstToken(a.Target)), a.Target)
	what := "Impede de abrir junto com o Windows, guardando o comando " +
		"original pra desfazer quando quiser. Não desinstala o programa: " +
		"ele continua podendo ser aberto na mão."
	if a.Source == "Pasta Startup" {
		what = "Move o atalho/arquivo da pasta Startup pra quarentena " +
			"(não apaga), então ele para de abrir com o Windows. Dá pra " +
			"restaurar com um clique. Não desinstala o programa."
	}
	return &scanAction{
		Kind: "inicializacao", Removable: true, Known: known, Warning: warn,
		Title:       "Tirar da inicialização: " + a.Name,
		WhatHappens: what,
		Name:        a.Name, Source: a.Source, Target: a.Target,
	}
}

func servicoAction(s scanService) *scanAction {
	known, warn := knownFields(s.Display+" "+s.Name, s.Path)
	return &scanAction{
		Kind: "servico", Removable: true, Known: known, Warning: warn,
		Title: "Parar e desativar serviço: " + s.Display,
		WhatHappens: "Para o serviço agora e impede ele de ligar com o " +
			"Windows (NÃO deleta o serviço). O estado anterior fica " +
			"guardado pra desfazer. Se for serviço de um programa teu, " +
			"aquele programa pode parar de funcionar até desfazer.",
		Name: s.Display, ServiceName: s.Name, Path: s.Path,
	}
}

func remotoAction(kind, title, what, prev string) *scanAction {
	return &scanAction{
		Kind: "remoto", Removable: true,
		Title:       "Desativar: " + title,
		WhatHappens: what + " O estado anterior fica guardado pra desfazer.",
		RemoteKind:  kind, PrevValue: prev,
	}
}

func orientacaoAction(title, guidance string) *scanAction {
	return &scanAction{
		Kind: "orientacao", Removable: false,
		Title: title, Guidance: guidance,
		WhatHappens: "O WolfTune não remove isto automaticamente — segue a orientação.",
	}
}

// ---------- plano de remoção ----------

type removalPlanItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	WhatHappens string `json:"whatHappens"`
	Warning     string `json:"warning,omitempty"`
	Known       bool   `json:"known,omitempty"`
}

// buildRemovalPlan monta o plano só com itens marcados que existem, são
// removíveis e não são OK. Item desconhecido/orientação é recusado com
// motivo, nunca executado em silêncio.
func buildRemovalPlan(ids []string, lookup func(string) (*scanAction, bool)) ([]*scanAction, []string) {
	var plan []*scanAction
	var recusados []string
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		a, ok := lookup(id)
		if !ok {
			recusados = append(recusados, id+": item não encontrado (rode a varredura de novo)")
			continue
		}
		if !a.Removable {
			recusados = append(recusados, a.Title+": não é removível pelo WolfTune, só orientação")
			continue
		}
		plan = append(plan, a)
	}
	return plan, recusados
}

func planItems(plan []*scanAction) []removalPlanItem {
	out := []removalPlanItem{}
	for _, a := range plan {
		out = append(out, removalPlanItem{
			ID: a.ID, Kind: a.Kind, Title: a.Title,
			WhatHappens: a.WhatHappens, Warning: a.Warning, Known: a.Known,
		})
	}
	return out
}

// ---------- registros persistidos (desfazer + quarentena) ----------

type quarantineEntry struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	OriginalPath   string `json:"originalPath"`
	QuarantinePath string `json:"quarantinePath"`
	Hash           string `json:"hash"`
	When           string `json:"when"`
	Restored       bool   `json:"restored,omitempty"`
	Deleted        bool   `json:"deleted,omitempty"`
}

type removalRecord struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	Title        string            `json:"title"`
	When         string            `json:"when"`
	Detail       string            `json:"detail"`
	Undoable     bool              `json:"undoable"`
	Undone       bool              `json:"undone,omitempty"`
	QuarantineID string            `json:"quarantineId,omitempty"`
	Prev         map[string]string `json:"prev,omitempty"`
}

type removalStore struct {
	Records    []removalRecord   `json:"records"`
	Quarantine []quarantineEntry `json:"quarantine"`
}

func removalStorePath() string {
	if exe, err := os.Executable(); err == nil && exe != "" {
		return filepath.Join(filepath.Dir(exe), "wolftune-remocoes.json")
	}
	return "wolftune-remocoes.json"
}

func loadRemovalStore(path string) (removalStore, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return removalStore{}, nil
	}
	if err != nil {
		return removalStore{}, err
	}
	var st removalStore
	if err := json.Unmarshal(data, &st); err != nil {
		return removalStore{}, err
	}
	return st, nil
}

func saveRemovalStore(path string, st removalStore) error {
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

var (
	storeMu  sync.Mutex
	storeMem *removalStore
)

func removalStoreLocked() *removalStore {
	if storeMem == nil {
		st, err := loadRemovalStore(removalStorePath())
		if err != nil {
			logReport("Remoção guiada: não consegui ler wolftune-remocoes.json (" + err.Error() + ")")
			st = removalStore{}
		}
		storeMem = &st
	}
	return storeMem
}

func persistRemovalStoreLocked() error {
	return saveRemovalStore(removalStorePath(), *removalStoreLocked())
}

func addRemovalRecord(rec removalRecord) removalRecord {
	storeMu.Lock()
	defer storeMu.Unlock()
	st := removalStoreLocked()
	if rec.ID == "" {
		rec.ID = fmt.Sprintf("rec-%d", time.Now().UnixNano())
	}
	if rec.When == "" {
		rec.When = time.Now().Format("02/01/2006 15:04:05")
	}
	st.Records = append(st.Records, rec)
	if err := persistRemovalStoreLocked(); err != nil {
		logReport("Remoção guiada: não consegui gravar wolftune-remocoes.json: " + err.Error())
	}
	return rec
}

func addQuarantineEntry(e quarantineEntry) quarantineEntry {
	storeMu.Lock()
	defer storeMu.Unlock()
	st := removalStoreLocked()
	st.Quarantine = append(st.Quarantine, e)
	if err := persistRemovalStoreLocked(); err != nil {
		logReport("Quarentena: não consegui gravar wolftune-remocoes.json: " + err.Error())
	}
	return e
}

func removalStoreSnapshot() removalStore {
	storeMu.Lock()
	defer storeMu.Unlock()
	st := removalStoreLocked()
	out := removalStore{
		Records:    append([]removalRecord{}, st.Records...),
		Quarantine: append([]quarantineEntry{}, st.Quarantine...),
	}
	if out.Records == nil {
		out.Records = []removalRecord{}
	}
	if out.Quarantine == nil {
		out.Quarantine = []quarantineEntry{}
	}
	return out
}

// ---------- quarentena ----------

func quarantineDir() string {
	if pd := os.Getenv("ProgramData"); pd != "" {
		return filepath.Join(pd, "WolfTune", "quarentena")
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return filepath.Join(filepath.Dir(exe), "WolfTune-Quarentena")
	}
	return "WolfTune-Quarentena"
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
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

// prepareQuarantine calcula hash e destino único, sem mover nada ainda.
func prepareQuarantine(src, dir, title string) (quarantineEntry, error) {
	info, err := os.Stat(src)
	if err != nil {
		return quarantineEntry{}, fmt.Errorf("arquivo não encontrado: %s", src)
	}
	if info.IsDir() {
		return quarantineEntry{}, fmt.Errorf("isto é uma pasta, não um arquivo: %s", src)
	}
	hash, err := hashFileSHA256(src)
	if err != nil {
		return quarantineEntry{}, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return quarantineEntry{}, err
	}
	stamp := time.Now().Format("20060102-150405")
	base := filepath.Base(strings.ReplaceAll(src, `\`, "/"))
	dest := filepath.Join(dir, stamp+"-"+hash[:8]+"-"+base)
	for i := 1; ; i++ {
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			break
		}
		dest = filepath.Join(dir, fmt.Sprintf("%s-%s-%d-%s", stamp, hash[:8], i, base))
	}
	return quarantineEntry{
		ID:             "q-" + stamp + "-" + hash[:8],
		Title:          title,
		OriginalPath:   src,
		QuarantinePath: dest,
		Hash:           hash,
		When:           time.Now().Format("02/01/2006 15:04:05"),
	}, nil
}

// moveFileGo move com fallback copiar+apagar (outro disco). Usado nos
// testes e fora do Windows; no Windows o executor usa PowerShell.
func moveFileGo(src, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	if err := os.Rename(src, dest); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		in.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		in.Close()
		out.Close()
		os.Remove(dest)
		return err
	}
	if err := out.Close(); err != nil {
		in.Close()
		os.Remove(dest)
		return err
	}
	in.Close()
	return os.Remove(src)
}

// quarantineFileTo move o arquivo pra quarentena e devolve o registro
// completo (caminho original, data, hash). Nunca apaga direto.
func quarantineFileTo(src, dir, title string) (quarantineEntry, error) {
	e, err := prepareQuarantine(src, dir, title)
	if err != nil {
		return e, err
	}
	if err := moveFileGo(src, e.QuarantinePath); err != nil {
		return e, fmt.Errorf("não consegui mover pra quarentena (arquivo em uso?): %v", err)
	}
	return e, nil
}

// restoreQuarantineEntry devolve o arquivo ao caminho original.
func restoreQuarantineEntry(e quarantineEntry) error {
	if e.Restored {
		return fmt.Errorf("este item já foi restaurado")
	}
	if e.Deleted {
		return fmt.Errorf("este item já foi apagado da quarentena")
	}
	if _, err := os.Stat(e.QuarantinePath); err != nil {
		return fmt.Errorf("arquivo não está mais na quarentena: %s", e.QuarantinePath)
	}
	if _, err := os.Stat(e.OriginalPath); err == nil {
		return fmt.Errorf("já existe um arquivo no caminho original (%s); não sobrescrevi nada", e.OriginalPath)
	}
	if runtime.GOOS == "windows" {
		script := "$ErrorActionPreference='Stop'; New-Item -ItemType Directory -Force -Path " +
			psQuote(filepath.Dir(e.OriginalPath)) + " | Out-Null; Move-Item -LiteralPath " +
			psQuote(e.QuarantinePath) + " -Destination " + psQuote(e.OriginalPath)
		if _, err := runPS(script, 60*time.Second); err != nil {
			return err
		}
		return nil
	}
	return moveFileGo(e.QuarantinePath, e.OriginalPath)
}

// deleteQuarantineEntry apaga da quarentena — só com confirmação explícita.
func deleteQuarantineEntry(e quarantineEntry, confirmed bool) error {
	if !confirmed {
		return fmt.Errorf("apagar da quarentena exige confirmação explícita")
	}
	if e.Restored || e.Deleted {
		return fmt.Errorf("este item já saiu da quarentena")
	}
	if runtime.GOOS == "windows" {
		script := "$ErrorActionPreference='Stop'; Remove-Item -LiteralPath " +
			psQuote(e.QuarantinePath) + " -Force"
		_, err := runPS(script, 60*time.Second)
		return err
	}
	return os.Remove(e.QuarantinePath)
}

// ---------- comandos PowerShell puros (remover/desfazer) ----------

func killProcessCommand(pid int, name string) string {
	procName := strings.TrimSuffix(name, ".exe")
	return "$ErrorActionPreference='Stop'; $p=Get-Process -Id " + strconv.Itoa(pid) +
		" -ErrorAction Stop; if ($p.ProcessName -ne " + psQuote(procName) +
		") { throw 'O processo com esse número mudou desde a varredura; rode a varredura de novo.' }" +
		"; Stop-Process -Id " + strconv.Itoa(pid) + " -Force"
}

// autostartRegPath traduz a fonte exibida pro caminho de registro.
func autostartRegPath(source string) (string, bool) {
	switch source {
	case "Registro HKCU Run":
		return `HKCU:\Software\Microsoft\Windows\CurrentVersion\Run`, true
	case "Registro HKCU RunOnce":
		return `HKCU:\Software\Microsoft\Windows\CurrentVersion\RunOnce`, true
	case "Registro HKLM Run":
		return `HKLM:\Software\Microsoft\Windows\CurrentVersion\Run`, true
	case "Registro HKLM RunOnce":
		return `HKLM:\Software\Microsoft\Windows\CurrentVersion\RunOnce`, true
	case "Registro HKLM Run (32 bits)":
		return `HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Run`, true
	}
	return "", false
}

func autostartRemoveCommand(source, name string) (string, bool) {
	if path, ok := autostartRegPath(source); ok {
		return "$ErrorActionPreference='Stop'; Remove-ItemProperty -Path " +
			psQuote(path) + " -Name " + psQuote(name), true
	}
	if source == "Tarefa agendada" {
		taskPath, taskName := splitTaskName(name)
		return "$ErrorActionPreference='Stop'; Disable-ScheduledTask -TaskPath " +
			psQuote(taskPath) + " -TaskName " + psQuote(taskName) + " | Out-Null", true
	}
	return "", false // Pasta Startup vai pra quarentena, não por comando
}

func autostartUndoCommand(source, name, target string) (string, bool) {
	if path, ok := autostartRegPath(source); ok {
		return "$ErrorActionPreference='Stop'; New-Item -Path " + psQuote(path) +
			" -Force | Out-Null; New-ItemProperty -Path " + psQuote(path) +
			" -Name " + psQuote(name) + " -Value " + psQuote(target) +
			" -PropertyType String -Force | Out-Null", true
	}
	if source == "Tarefa agendada" {
		taskPath, taskName := splitTaskName(name)
		return "$ErrorActionPreference='Stop'; Enable-ScheduledTask -TaskPath " +
			psQuote(taskPath) + " -TaskName " + psQuote(taskName) + " | Out-Null", true
	}
	return "", false
}

// splitTaskName: "\Pasta\NomeDaTarefa" -> ("\Pasta\", "NomeDaTarefa").
func splitTaskName(full string) (string, string) {
	full = strings.TrimSpace(full)
	if i := strings.LastIndex(full, `\`); i >= 0 {
		return full[:i+1], full[i+1:]
	}
	return `\`, full
}

// serviceDisableCommand captura o estado anterior (PREV=modo|estado) e
// só depois para e desativa. Não deleta o serviço.
func serviceDisableCommand(name string) string {
	return "$ErrorActionPreference='Stop'; $s=Get-CimInstance Win32_Service -Filter " +
		psQuote("Name='"+strings.ReplaceAll(name, "'", "''")+"'") +
		"; if (-not $s) { throw 'Serviço não encontrado.' }" +
		"; \"PREV=$($s.StartMode)|$($s.State)\"" +
		"; Stop-Service -Name " + psQuote(name) + " -Force -ErrorAction SilentlyContinue" +
		"; Set-Service -Name " + psQuote(name) + " -StartupType Disabled"
}

func parsePrevOutput(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "PREV=") {
			return strings.TrimPrefix(line, "PREV=")
		}
	}
	return ""
}

// serviceUndoCommand restaura modo de início e, se estava rodando, religa.
func serviceUndoCommand(name, prev string) (string, bool) {
	mode, state, ok := strings.Cut(prev, "|")
	if !ok || mode == "" {
		return "", false
	}
	startup := map[string]string{
		"Auto": "Automatic", "Manual": "Manual", "Disabled": "Disabled",
		"Boot": "Automatic", "System": "Automatic",
	}[mode]
	if startup == "" {
		return "", false
	}
	cmd := "$ErrorActionPreference='Stop'; Set-Service -Name " + psQuote(name) +
		" -StartupType " + startup
	if state == "Running" {
		cmd += "; Start-Service -Name " + psQuote(name)
	}
	return cmd, true
}

func remoteDisableCommand(kind string) (string, bool) {
	switch kind {
	case "rdp":
		return "$ErrorActionPreference='Stop'; $p='HKLM:\\SYSTEM\\CurrentControlSet\\Control\\Terminal Server'" +
			"; $v=(Get-ItemProperty -Path $p -Name fDenyTSConnections).fDenyTSConnections" +
			"; \"PREV=$v\"; Set-ItemProperty -Path $p -Name fDenyTSConnections -Value 1", true
	case "smb":
		return "$ErrorActionPreference='Stop'; $c=Get-SmbServerConfiguration" +
			"; \"PREV=$($c.EnableSMB2Protocol)\"" +
			"; Set-SmbServerConfiguration -EnableSMB2Protocol $false -Force", true
	case "winrm":
		return "$ErrorActionPreference='Stop'; $s=Get-CimInstance Win32_Service -Filter \"Name='WinRM'\"" +
			"; \"PREV=$($s.StartMode)|$($s.State)\"" +
			"; Stop-Service -Name 'WinRM' -Force -ErrorAction SilentlyContinue" +
			"; Set-Service -Name 'WinRM' -StartupType Disabled", true
	}
	return "", false
}

func remoteUndoCommand(kind, prev string) (string, bool) {
	switch kind {
	case "rdp":
		if prev != "0" && prev != "1" {
			return "", false
		}
		return "$ErrorActionPreference='Stop'; Set-ItemProperty -Path " +
			"'HKLM:\\SYSTEM\\CurrentControlSet\\Control\\Terminal Server' " +
			"-Name fDenyTSConnections -Value " + prev, true
	case "smb":
		v := "$false"
		if strings.EqualFold(prev, "True") {
			v = "$true"
		} else if !strings.EqualFold(prev, "False") {
			return "", false
		}
		return "$ErrorActionPreference='Stop'; Set-SmbServerConfiguration " +
			"-EnableSMB2Protocol " + v + " -Force", true
	case "winrm":
		return serviceUndoCommand("WinRM", prev)
	}
	return "", false
}

// undoCommandForRecord monta o desfazer a partir do estado anterior guardado.
func undoCommandForRecord(rec removalRecord) (string, bool) {
	switch rec.Kind {
	case "inicializacao":
		return autostartUndoCommand(rec.Prev["source"], rec.Prev["name"], rec.Prev["target"])
	case "servico":
		return serviceUndoCommand(rec.Prev["service"], rec.Prev["prev"])
	case "remoto":
		return remoteUndoCommand(rec.Prev["remoteKind"], rec.Prev["prev"])
	}
	return "", false
}

// ---------- executor real (Windows, via PowerShell) ----------

func executeOneRemoval(a *scanAction) (removalRecord, error) {
	rec := removalRecord{Kind: a.Kind, Title: a.Title, Prev: map[string]string{}}
	switch a.Kind {
	case "processo":
		if _, err := runPS(killProcessCommand(a.PID, a.Name), 30*time.Second); err != nil {
			return rec, err
		}
		rec.Detail = "Processo encerrado. Não volta sozinho — se era programa teu, abre de novo na mão."
		rec.Undoable = false
	case "arquivo":
		e, err := quarantineViaPS(a.Path, a.Title)
		if err != nil {
			return rec, err
		}
		rec.QuarantineID = e.ID
		rec.Undoable = true
		rec.Detail = "Arquivo movido pra quarentena (não apagado). Original: " +
			e.OriginalPath + " · hash " + e.Hash[:12] + "…"
	case "inicializacao":
		rec.Prev = map[string]string{"source": a.Source, "name": a.Name, "target": a.Target}
		if a.Source == "Pasta Startup" {
			e, err := quarantineViaPS(a.Target, a.Title)
			if err != nil {
				return rec, err
			}
			rec.QuarantineID = e.ID
			rec.Detail = "Item da pasta Startup movido pra quarentena (não apagado); não abre mais com o Windows."
		} else {
			cmd, ok := autostartRemoveCommand(a.Source, a.Name)
			if !ok {
				return rec, fmt.Errorf("não sei remover este tipo de inicialização: %s", a.Source)
			}
			if _, err := runPS(cmd, 30*time.Second); err != nil {
				return rec, err
			}
			rec.Detail = "Entrada de inicialização removida/desativada; comando original guardado pra desfazer."
		}
		rec.Undoable = true
	case "servico":
		out, err := runPS(serviceDisableCommand(a.ServiceName), 60*time.Second)
		if err != nil {
			return rec, err
		}
		prev := parsePrevOutput(out)
		rec.Prev = map[string]string{"service": a.ServiceName, "prev": prev}
		rec.Undoable = prev != ""
		rec.Detail = "Serviço parado e desativado (não deletado). Estado anterior: " + prev + "."
	case "remoto":
		cmd, ok := remoteDisableCommand(a.RemoteKind)
		if !ok {
			return rec, fmt.Errorf("tipo de acesso remoto desconhecido: %s", a.RemoteKind)
		}
		out, err := runPS(cmd, 60*time.Second)
		if err != nil {
			return rec, err
		}
		prev := parsePrevOutput(out)
		if prev == "" {
			prev = a.PrevValue
		}
		rec.Prev = map[string]string{"remoteKind": a.RemoteKind, "prev": prev}
		rec.Undoable = prev != ""
		rec.Detail = "Acesso remoto desativado. Estado anterior guardado pra desfazer."
		if a.RemoteKind == "rdp" {
			rec.Detail += " Pode precisar reiniciar pra porta fechar de vez."
		}
	default:
		return rec, fmt.Errorf("este item não é removível pelo WolfTune")
	}
	return rec, nil
}

// quarantineViaPS: no Windows move via PowerShell (comando visível no log);
// fora do Windows (testes) usa a movimentação em Go.
func quarantineViaPS(src, title string) (quarantineEntry, error) {
	dir := quarantineDir()
	if runtime.GOOS != "windows" {
		e, err := quarantineFileTo(src, dir, title)
		if err != nil {
			return e, err
		}
		return addQuarantineEntry(e), nil
	}
	e, err := prepareQuarantine(src, dir, title)
	if err != nil {
		return e, err
	}
	script := "$ErrorActionPreference='Stop'; Move-Item -LiteralPath " +
		psQuote(e.OriginalPath) + " -Destination " + psQuote(e.QuarantinePath)
	if _, err := runPS(script, 60*time.Second); err != nil {
		return e, fmt.Errorf("não consegui mover pra quarentena (arquivo em uso?): %v", err)
	}
	return addQuarantineEntry(e), nil
}

// ---------- execução do plano (confirmação obrigatória) ----------

type removalDeps struct {
	exec         func(*scanAction) (removalRecord, error)
	restorePoint func() (string, bool)
}

type removalResult struct {
	Title  string `json:"title"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// executeRemovalPlan: sem confirmed+ack, NADA executa. Ponto de restauração
// antes; se falhar e withoutRestore for false, devolve needsExtra=true sem
// remover nada. Falha num item não para os outros.
func executeRemovalPlan(plan []*scanAction, confirmed, ack, withoutRestore bool, deps removalDeps) (results []removalResult, needsExtra bool, restoreDetail string) {
	if !confirmed || !ack {
		return []removalResult{{Title: "Confirmação", OK: false,
			Detail: "Nada foi removido: a confirmação explícita não veio."}}, false, ""
	}
	if deps.restorePoint != nil {
		detail, ok := deps.restorePoint()
		restoreDetail = detail
		if !ok && !withoutRestore {
			return nil, true, detail
		}
	}
	for _, a := range plan {
		rec, err := deps.exec(a)
		if err != nil {
			results = append(results, removalResult{a.Title, false, "FALHOU: " + err.Error()})
			recordEvent("Varredura", "Remoção falhou", a.Title+": "+err.Error())
			continue
		}
		rec = addRemovalRecord(rec)
		results = append(results, removalResult{a.Title, true, "OK: " + rec.Detail})
		recordEvent("Varredura", "Item removido", a.Title+" — "+rec.Detail)
		logReport("Remoção guiada: " + a.Title + " — " + rec.Detail)
	}
	return results, false, restoreDetail
}

// ---------- HTTP ----------

func registerRemoval(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(v)
	}
	decodeIDs := func(r *http.Request) ([]string, map[string]any) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		var ids []string
		if raw, ok := body["ids"].([]any); ok {
			for _, v := range raw {
				if s, ok := v.(string); ok {
					ids = append(ids, s)
				}
			}
		}
		return ids, body
	}

	// Plano: lista exatamente o que será feito, sem executar nada.
	mux.HandleFunc("/api/scan/removal/plan", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, map[string]any{"error": "usa POST"})
			return
		}
		ids, _ := decodeIDs(r)
		plan, recusados := buildRemovalPlan(ids, lookupScanAction)
		recordEvent("Varredura", "Plano de remoção revisado",
			fmt.Sprintf("%d item(ns) marcados, %d recusado(s)", len(plan), len(recusados)))
		writeJSON(w, map[string]any{
			"items": planItems(plan), "refused": recusados,
			"note": "Antes de remover, o WolfTune cria um ponto de restauração. " +
				"Arquivo suspeito vai pra quarentena (não é apagado). " +
				"Processo encerrado não volta sozinho. Cancelar não faz nada.",
		})
	}))

	mux.HandleFunc("/api/scan/removal/execute", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, map[string]any{"error": "usa POST"})
			return
		}
		ids, body := decodeIDs(r)
		confirmed, _ := body["confirmed"].(bool)
		ack, _ := body["ack"].(bool)
		withoutRestore, _ := body["withoutRestorePoint"].(bool)
		plan, recusados := buildRemovalPlan(ids, lookupScanAction)
		if len(plan) == 0 {
			writeJSON(w, map[string]any{"error": "nenhum item removível marcado", "refused": recusados})
			return
		}
		deps := removalDeps{exec: executeOneRemoval}
		if !optRestoreOK {
			deps.restorePoint = optCreateRestorePoint
		}
		results, needsExtra, restoreDetail := executeRemovalPlan(
			plan, confirmed, ack, withoutRestore, deps)
		if needsExtra {
			writeJSON(w, map[string]any{
				"needsExtraConfirmation": true,
				"restorePoint":           restoreDetail,
				"detail": "Não consegui criar o ponto de restauração e NÃO " +
					"removi nada. " + restoreDetail,
			})
			return
		}
		writeJSON(w, map[string]any{
			"results": results, "refused": recusados, "restorePoint": restoreDetail,
		})
	}))

	mux.HandleFunc("/api/scan/removals", auth(func(w http.ResponseWriter, r *http.Request) {
		st := removalStoreSnapshot()
		writeJSON(w, map[string]any{
			"records": st.Records, "quarantine": st.Quarantine,
			"quarantineDir": quarantineDir(),
		})
	}))

	mux.HandleFunc("/api/scan/removal/undo", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, map[string]any{"error": "usa POST"})
			return
		}
		var body struct {
			RecordID string `json:"recordId"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		detail, err := undoRemoval(body.RecordID)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "detail": detail})
	}))

	mux.HandleFunc("/api/scan/quarantine/restore", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, map[string]any{"error": "usa POST"})
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		detail, err := restoreQuarantineByID(body.ID)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "detail": detail})
	}))

	mux.HandleFunc("/api/scan/quarantine/delete", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, map[string]any{"error": "usa POST"})
			return
		}
		var body struct {
			ID        string `json:"id"`
			Confirmed bool   `json:"confirmed"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		detail, err := deleteQuarantineByID(body.ID, body.Confirmed)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "detail": detail})
	}))
}

// undoRemoval desfaz um registro (inicialização/serviço/remoto via
// PowerShell; arquivo/startup restaurando da quarentena).
func undoRemoval(recordID string) (string, error) {
	storeMu.Lock()
	st := removalStoreLocked()
	var rec *removalRecord
	for i := range st.Records {
		if st.Records[i].ID == recordID {
			rec = &st.Records[i]
			break
		}
	}
	if rec == nil {
		storeMu.Unlock()
		return "", fmt.Errorf("registro não encontrado")
	}
	if rec.Undone {
		storeMu.Unlock()
		return "", fmt.Errorf("este item já foi desfeito")
	}
	if !rec.Undoable {
		storeMu.Unlock()
		return "", fmt.Errorf("este item não tem desfazer (processo encerrado não volta sozinho)")
	}
	snapshot := *rec
	storeMu.Unlock()

	if snapshot.QuarantineID != "" {
		if _, err := restoreQuarantineByID(snapshot.QuarantineID); err != nil {
			return "", err
		}
	} else {
		cmd, ok := undoCommandForRecord(snapshot)
		if !ok {
			return "", fmt.Errorf("estado anterior incompleto; não mexi em nada")
		}
		if _, err := runPS(cmd, 60*time.Second); err != nil {
			return "", err
		}
	}
	storeMu.Lock()
	for i := range removalStoreLocked().Records {
		if removalStoreLocked().Records[i].ID == recordID {
			removalStoreLocked().Records[i].Undone = true
		}
	}
	persistRemovalStoreLocked()
	storeMu.Unlock()
	detail := "Desfeito: " + snapshot.Title + " voltou ao estado anterior."
	recordEvent("Varredura", "Remoção desfeita", snapshot.Title)
	logReport("Remoção guiada desfeita: " + snapshot.Title)
	return detail, nil
}

func restoreQuarantineByID(id string) (string, error) {
	storeMu.Lock()
	st := removalStoreLocked()
	var entry *quarantineEntry
	for i := range st.Quarantine {
		if st.Quarantine[i].ID == id {
			entry = &st.Quarantine[i]
			break
		}
	}
	if entry == nil {
		storeMu.Unlock()
		return "", fmt.Errorf("item de quarentena não encontrado")
	}
	snapshot := *entry
	storeMu.Unlock()

	if err := restoreQuarantineEntry(snapshot); err != nil {
		return "", err
	}
	storeMu.Lock()
	for i := range removalStoreLocked().Quarantine {
		if removalStoreLocked().Quarantine[i].ID == id {
			removalStoreLocked().Quarantine[i].Restored = true
		}
	}
	persistRemovalStoreLocked()
	storeMu.Unlock()
	detail := "Restaurado pra " + snapshot.OriginalPath + "."
	recordEvent("Varredura", "Arquivo restaurado da quarentena", snapshot.OriginalPath)
	logReport("Quarentena: restaurado " + snapshot.OriginalPath)
	return detail, nil
}

func deleteQuarantineByID(id string, confirmed bool) (string, error) {
	if !confirmed {
		return "", fmt.Errorf("apagar da quarentena exige confirmação explícita; nada foi apagado")
	}
	storeMu.Lock()
	st := removalStoreLocked()
	var entry *quarantineEntry
	for i := range st.Quarantine {
		if st.Quarantine[i].ID == id {
			entry = &st.Quarantine[i]
			break
		}
	}
	if entry == nil {
		storeMu.Unlock()
		return "", fmt.Errorf("item de quarentena não encontrado")
	}
	snapshot := *entry
	storeMu.Unlock()

	if err := deleteQuarantineEntry(snapshot, true); err != nil {
		return "", err
	}
	storeMu.Lock()
	for i := range removalStoreLocked().Quarantine {
		if removalStoreLocked().Quarantine[i].ID == id {
			removalStoreLocked().Quarantine[i].Deleted = true
		}
	}
	persistRemovalStoreLocked()
	storeMu.Unlock()
	detail := "Apagado da quarentena: " + snapshot.OriginalPath + " (sem volta agora)."
	recordEvent("Varredura", "Arquivo apagado da quarentena", snapshot.OriginalPath)
	logReport("Quarentena: apagado " + snapshot.OriginalPath)
	return detail, nil
}
