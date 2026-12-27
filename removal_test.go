package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemocaoNadaPreMarcadoEOKSemCaixa(t *testing.T) {
	// Ação nasce desmarcada e continua desmarcada ao registrar.
	a := processoAction(scanProc{PID: 123, Name: "DiscordPTB.exe",
		Path: `C:\Users\usuario\AppData\Local\DiscordPTB\DiscordPTB.exe`}, "")
	if a == nil || a.Checked {
		t.Fatalf("ação deveria existir e vir desmarcada: %+v", a)
	}
	if !a.Known || a.Warning == "" {
		t.Errorf("Discord deveria vir com aviso de programa conhecido")
	}
	f := scanFinding{scanStrange, "Processo", "detalhe", nil}.withAction(a)
	if f.Action.Checked || f.Action.ID == "" {
		t.Errorf("caixa tem que ficar vazia e com ID: %+v", f.Action)
	}
	// Item OK não tem ação (sem caixa na interface).
	ok := scanFinding{scanOK, "tudo certo", "detalhe", nil}
	if ok.Action != nil {
		t.Errorf("item OK não pode ter caixa de remoção")
	}
	// Orientação não é removível e o plano recusa.
	g := orientacaoAction("Conta", "confere nas Configurações")
	plan, recusados := buildRemovalPlan([]string{"x"}, func(string) (*scanAction, bool) {
		return g, true
	})
	if len(plan) != 0 || len(recusados) != 1 {
		t.Errorf("orientação não pode entrar no plano: plan=%v recusados=%v", plan, recusados)
	}
}

func TestRemocaoPlanoDosMarcados(t *testing.T) {
	reg := map[string]*scanAction{
		"a": {ID: "a", Kind: "processo", Title: "Encerrar X", Removable: true},
		"b": {ID: "b", Kind: "orientacao", Title: "Conta", Removable: false},
	}
	lookup := func(id string) (*scanAction, bool) { v, ok := reg[id]; return v, ok }
	plan, recusados := buildRemovalPlan([]string{"a", "a", "b", "zzz"}, lookup)
	if len(plan) != 1 || plan[0].ID != "a" {
		t.Errorf("plano deveria ter só o item a uma vez: %+v", plan)
	}
	if len(recusados) != 2 {
		t.Errorf("esperava 2 recusados (orientação + desconhecido): %v", recusados)
	}
	items := planItems(plan)
	if len(items) != 1 || items[0].Title != "Encerrar X" {
		t.Errorf("itens do plano errados: %+v", items)
	}
}

func TestRemocaoSemConfirmacaoNadaExecuta(t *testing.T) {
	chamou := 0
	deps := removalDeps{
		exec: func(a *scanAction) (removalRecord, error) {
			chamou++
			return removalRecord{Kind: a.Kind, Title: a.Title}, nil
		},
		restorePoint: func() (string, bool) { return "ok", true },
	}
	plan := []*scanAction{{Kind: "processo", Title: "X", Removable: true}}
	for _, tc := range [][2]bool{{false, false}, {true, false}, {false, true}} {
		results, needsExtra, _ := executeRemovalPlan(plan, tc[0], tc[1], false, deps)
		if chamou != 0 || needsExtra || len(results) != 1 || results[0].OK {
			t.Errorf("sem confirmação completa nada pode executar: tc=%v chamou=%d results=%+v", tc, chamou, results)
		}
	}
}

func TestRemocaoPontoRestauracaoEContinuaAposFalha(t *testing.T) {
	// Sem ponto de restauração e sem confirmação extra: nada remove.
	chamou := 0
	deps := removalDeps{
		exec: func(a *scanAction) (removalRecord, error) {
			chamou++
			if a.Title == "falha" {
				return removalRecord{}, errors.New("arquivo em uso")
			}
			return removalRecord{Kind: a.Kind, Title: a.Title, Detail: "feito"}, nil
		},
		restorePoint: func() (string, bool) { return "proteção desligada", false },
	}
	plan := []*scanAction{
		{Kind: "arquivo", Title: "falha", Removable: true},
		{Kind: "processo", Title: "ok", Removable: true},
	}
	_, needsExtra, detail := executeRemovalPlan(plan, true, true, false, deps)
	if !needsExtra || chamou != 0 || detail == "" {
		t.Errorf("sem ponto e sem confirmação extra tinha que parar: needsExtra=%v chamou=%d", needsExtra, chamou)
	}
	// Com confirmação extra pra seguir sem ponto: executa, falha não para o resto.
	results, needsExtra, _ := executeRemovalPlan(plan, true, true, true, deps)
	if needsExtra || len(results) != 2 || results[0].OK || !results[1].OK {
		t.Errorf("falha num item não pode parar os outros: %+v", results)
	}
	if !strings.Contains(results[0].Detail, "FALHOU") {
		t.Errorf("resultado da falha tem que dizer FALHOU: %+v", results[0])
	}
}

func TestQuarentenaMoverRegistrarRestaurarApagar(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "Downloads", "suspeito.exe")
	os.MkdirAll(filepath.Dir(src), 0755)
	os.WriteFile(src, []byte("conteudo suspeito"), 0644)
	qdir := filepath.Join(dir, "quarentena")

	e, err := quarantineFileTo(src, qdir, "Arquivo suspeito: suspeito.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("arquivo tinha que sair do lugar original")
	}
	if _, err := os.Stat(e.QuarantinePath); err != nil {
		t.Errorf("arquivo tinha que estar na quarentena: %v", err)
	}
	if e.OriginalPath != src || e.Hash == "" || e.When == "" {
		t.Errorf("registro incompleto (original/data/hash): %+v", e)
	}
	hash, _ := hashFileSHA256(e.QuarantinePath)
	if hash != e.Hash {
		t.Errorf("hash registrado não bate: %s != %s", e.Hash, hash)
	}
	// Apagar sem confirmação: recusado, arquivo continua lá.
	if err := deleteQuarantineEntry(e, false); err == nil {
		t.Errorf("apagar da quarentena sem confirmação tinha que recusar")
	}
	if _, err := os.Stat(e.QuarantinePath); err != nil {
		t.Errorf("sem confirmação o arquivo tinha que continuar na quarentena")
	}
	// Restaurar volta ao lugar original, com o mesmo conteúdo.
	if err := restoreQuarantineEntry(e); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil || string(data) != "conteudo suspeito" {
		t.Errorf("restaurado errado: %q %v", data, err)
	}
	// De novo pra quarentena e apagar COM confirmação.
	e2, err := quarantineFileTo(src, qdir, "de novo")
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteQuarantineEntry(e2, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e2.QuarantinePath); !os.IsNotExist(err) {
		t.Errorf("com confirmação tinha que apagar da quarentena")
	}
}

func TestQuarentenaNaoSobrescreveOriginal(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.exe")
	os.WriteFile(src, []byte("um"), 0644)
	e, err := quarantineFileTo(src, filepath.Join(dir, "q"), "a")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(src, []byte("outro"), 0644) // algo novo no lugar original
	if err := restoreQuarantineEntry(e); err == nil {
		t.Errorf("restaurar não pode sobrescrever arquivo existente")
	}
	data, _ := os.ReadFile(src)
	if string(data) != "outro" {
		t.Errorf("arquivo existente foi mexido: %q", data)
	}
}

func TestArquivoQuarentenavelSoLugarSuspeito(t *testing.T) {
	casos := []struct {
		name, path string
		want       bool
	}{
		{"x.exe", `C:\Users\usuario\Downloads\x.exe`, true},
		{"x.exe", `C:\Users\usuario\AppData\Local\Temp\x.exe`, true},
		{"svchost.exe", `C:\Users\usuario\svchost.exe`, true}, // nome falso
		{"roda.bat", `C:\Users\usuario\AppData\roda.bat`, true},
		{"DiscordPTB.exe", `C:\Users\usuario\AppData\Local\DiscordPTB\DiscordPTB.exe`, false},
		{"brave.exe", `C:\Program Files\BraveSoftware\brave.exe`, false},
	}
	for _, c := range casos {
		if got := arquivoQuarentenavel(c.name, c.path); got != c.want {
			t.Errorf("arquivoQuarentenavel(%s,%s)=%v, quer %v", c.name, c.path, got, c.want)
		}
	}
}

func TestDesfazerInicializacaoRoundTrip(t *testing.T) {
	a := scanAutoStart{Source: "Registro HKCU Run", Name: "CoisaEstranha",
		Target: `C:\Users\usuario\Downloads\coisa.exe -silencioso`}
	remover, ok := autostartRemoveCommand(a.Source, a.Name)
	if !ok || !strings.Contains(remover, "Remove-ItemProperty") ||
		!strings.Contains(remover, "CoisaEstranha") {
		t.Errorf("comando de remover errado: %s", remover)
	}
	rec := removalRecord{Kind: "inicializacao",
		Prev: map[string]string{"source": a.Source, "name": a.Name, "target": a.Target}}
	desfazer, ok := undoCommandForRecord(rec)
	if !ok || !strings.Contains(desfazer, "New-ItemProperty") ||
		!strings.Contains(desfazer, a.Target) {
		t.Errorf("desfazer tem que restaurar o comando original exato: %s", desfazer)
	}
	// Tarefa agendada: desativar/ativar, sem deletar.
	remover, ok = autostartRemoveCommand("Tarefa agendada", `\MinhaPasta\TarefaX`)
	if !ok || !strings.Contains(remover, "Disable-ScheduledTask") ||
		!strings.Contains(remover, "TarefaX") {
		t.Errorf("tarefa tinha que ser desativada, não deletada: %s", remover)
	}
	desfazer, ok = autostartUndoCommand("Tarefa agendada", `\MinhaPasta\TarefaX`, "")
	if !ok || !strings.Contains(desfazer, "Enable-ScheduledTask") {
		t.Errorf("desfazer da tarefa errado: %s", desfazer)
	}
}

func TestDesfazerServicoERemotoRoundTrip(t *testing.T) {
	cmd := serviceDisableCommand("ServicoEstranho")
	if !strings.Contains(cmd, "PREV=") || !strings.Contains(cmd, "Stop-Service") ||
		!strings.Contains(cmd, "-StartupType Disabled") || strings.Contains(cmd, "sc.exe delete") {
		t.Errorf("desativar serviço errado (tem que guardar estado e não deletar): %s", cmd)
	}
	prev := parsePrevOutput("PREV=Auto|Running\r\n")
	if prev != "Auto|Running" {
		t.Errorf("parse do estado anterior errado: %q", prev)
	}
	undo, ok := serviceUndoCommand("ServicoEstranho", prev)
	if !ok || !strings.Contains(undo, "-StartupType Automatic") ||
		!strings.Contains(undo, "Start-Service") {
		t.Errorf("desfazer serviço tinha que voltar Auto e religar: %s", undo)
	}
	undo, ok = serviceUndoCommand("ServicoEstranho", "Manual|Stopped")
	if !ok || !strings.Contains(undo, "-StartupType Manual") ||
		strings.Contains(undo, "Start-Service") {
		t.Errorf("serviço parado não pode religar no desfazer: %s", undo)
	}
	// Remoto: RDP e SMB guardam o valor anterior e restauram ele.
	dis, _ := remoteDisableCommand("rdp")
	if !strings.Contains(dis, "PREV=") || !strings.Contains(dis, "fDenyTSConnections -Value 1") {
		t.Errorf("desativar RDP errado: %s", dis)
	}
	undo, ok = remoteUndoCommand("rdp", "0")
	if !ok || !strings.Contains(undo, "fDenyTSConnections -Value 0") {
		t.Errorf("desfazer RDP errado: %s", undo)
	}
	undo, ok = remoteUndoCommand("smb", "True")
	if !ok || !strings.Contains(undo, "-EnableSMB2Protocol $true") {
		t.Errorf("desfazer SMB errado: %s", undo)
	}
	if _, ok := remoteUndoCommand("rdp", "lixo"); ok {
		t.Errorf("estado anterior inválido não pode gerar comando")
	}
}

func TestKillProcessConfereNomeAntes(t *testing.T) {
	cmd := killProcessCommand(4321, "estranho.exe")
	if !strings.Contains(cmd, "Get-Process -Id 4321") ||
		!strings.Contains(cmd, "'estranho'") ||
		!strings.Contains(cmd, "Stop-Process -Id 4321") {
		t.Errorf("encerrar processo tem que conferir o nome antes (PID pode ser reusado): %s", cmd)
	}
}

func TestStoreRemocoesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wolftune-remocoes.json")
	st := removalStore{
		Records: []removalRecord{{ID: "r1", Kind: "servico", Title: "Serviço X",
			Undoable: true, Prev: map[string]string{"service": "X", "prev": "Auto|Running"}}},
		Quarantine: []quarantineEntry{{ID: "q1", OriginalPath: `C:\a\b.exe`,
			QuarantinePath: `C:\q\b.exe`, Hash: "abc", When: "27/12/2026 00:30:00"}},
	}
	if err := saveRemovalStore(path, st); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadRemovalStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Records) != 1 || loaded.Records[0].Prev["prev"] != "Auto|Running" ||
		len(loaded.Quarantine) != 1 || loaded.Quarantine[0].Hash != "abc" {
		t.Errorf("round-trip do registro errado: %+v", loaded)
	}
	if _, err := loadRemovalStore(filepath.Join(t.TempDir(), "nada.json")); err != nil {
		t.Errorf("arquivo inexistente = vazio sem erro: %v", err)
	}
}
