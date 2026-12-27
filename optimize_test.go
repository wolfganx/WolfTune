package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOptWindowsVersion(t *testing.T) {
	cases := map[int]string{19045: "10", 22631: "11", 26100: "11", 9600: "desconhecido",
		10240: "10", 22000: "11", 0: "desconhecido"}
	for build, want := range cases {
		if got := optWindowsVersion(build); got != want {
			t.Errorf("optWindowsVersion(%d)=%q, quer %q", build, got, want)
		}
	}
}

func TestOptApplicable(t *testing.T) {
	widgets, _ := optItemByID("widgets")
	segundo, _ := optItemByID("segundo-plano")
	telemetria, _ := optItemByID("telemetria")
	if optApplicable(widgets, "10") {
		t.Error("widgets (só 11) não pode ser aplicável no Windows 10")
	}
	if !optApplicable(widgets, "11") {
		t.Error("widgets devia ser aplicável no Windows 11")
	}
	if optApplicable(segundo, "11") || !optApplicable(segundo, "10") {
		t.Error("segundo-plano é só Windows 10")
	}
	if !optApplicable(telemetria, "10") || !optApplicable(telemetria, "11") {
		t.Error("telemetria é 10 e 11")
	}
	if optApplicable(widgets, "desconhecido") {
		t.Error("item de uma versão só fica bloqueado se a versão é desconhecida")
	}
	if widgets.AppliesTo != "só 11" || segundo.AppliesTo != "só 10" {
		t.Error("appliesTo fora do contrato")
	}
}

func TestOptSaveLoadStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "wolftune-estado.json")
	tres := int64(3)
	st := optSavedState{Version: 1, Entries: map[string]optSavedEntry{
		"telemetria": {ID: "telemetria", PreviousPresent: true, PreviousInt: &tres,
			Values: []optSavedValue{{Path: `HKLM:\SOFTWARE\Policies\Microsoft\Windows\DataCollection`,
				Name: "AllowTelemetry", Present: true, Kind: "Int32", Int: 3, Str: "3"}},
			UndoCommand: "comando-de-desfazer"},
		"efeitos-visuais": {ID: "efeitos-visuais", PreviousPresent: false,
			Values: []optSavedValue{{Path: `HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\VisualEffects`,
				Name: "VisualFXSetting", Present: false}}},
		"energia": {ID: "energia", PreviousPresent: true,
			PreviousString: "381b4222-f694-41f0-9685-ff5bb260df2e"},
	}}
	if err := optSaveState(path, st); err != nil {
		t.Fatal(err)
	}
	got, err := optLoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	tel := got.Entries["telemetria"]
	if !tel.PreviousPresent || tel.PreviousInt == nil || *tel.PreviousInt != 3 ||
		tel.UndoCommand != "comando-de-desfazer" || len(tel.Values) != 1 || tel.Values[0].Int != 3 {
		t.Errorf("telemetria não voltou igual: %+v", tel)
	}
	efe := got.Entries["efeitos-visuais"]
	if efe.PreviousPresent || len(efe.Values) != 1 || efe.Values[0].Present {
		t.Errorf("valor ausente não voltou ausente: %+v", efe)
	}
	if got.Entries["energia"].PreviousString != "381b4222-f694-41f0-9685-ff5bb260df2e" {
		t.Errorf("guid anterior não voltou: %+v", got.Entries["energia"])
	}
	// arquivo inexistente = estado vazio, sem erro
	vazio, err := optLoadState(filepath.Join(t.TempDir(), "nao-existe.json"))
	if err != nil || len(vazio.Entries) != 0 {
		t.Errorf("inexistente devia ser vazio sem erro: %v %+v", err, vazio)
	}
	// arquivo corrompido = erro (não finge que está tudo bem)
	ruim := filepath.Join(t.TempDir(), "ruim.json")
	os.WriteFile(ruim, []byte("{quebrado"), 0600)
	if _, err := optLoadState(ruim); err == nil {
		t.Error("json corrompido devia dar erro")
	}
}

func TestOptTelemetriaApplyUndoCommands(t *testing.T) {
	apply, ok := optApplyCommand("telemetria")
	if !ok || !strings.Contains(apply, "AllowTelemetry") ||
		!strings.Contains(apply, "-Value 0") ||
		!strings.Contains(apply, `HKLM:\SOFTWARE\Policies\Microsoft\Windows\DataCollection`) {
		t.Fatalf("apply telemetria errado: %q", apply)
	}
	// anterior presente (3): desfazer volta pro 3 exato
	undo, ok := optUndoCommand("telemetria", optSavedEntry{ID: "telemetria",
		Values: []optSavedValue{{Name: "AllowTelemetry", Present: true, Kind: "Int32", Int: 3}}})
	if !ok || !strings.Contains(undo, "-Value 3") || strings.Contains(undo, "Remove-ItemProperty") {
		t.Fatalf("undo telemetria (presente) errado: %q", undo)
	}
	// anterior ausente: desfazer apaga o valor que o WolfTune criou
	undo, ok = optUndoCommand("telemetria", optSavedEntry{ID: "telemetria",
		Values: []optSavedValue{{Name: "AllowTelemetry", Present: false}}})
	if !ok || !strings.Contains(undo, "Remove-ItemProperty") ||
		!strings.Contains(undo, "AllowTelemetry") || strings.Contains(undo, "New-ItemProperty") {
		t.Fatalf("undo telemetria (ausente) errado: %q", undo)
	}
}

func TestOptEfeitosVisuaisApplyUndoCommands(t *testing.T) {
	apply, ok := optApplyCommand("efeitos-visuais")
	if !ok || !strings.Contains(apply, "VisualFXSetting") || !strings.Contains(apply, "-Value 2") {
		t.Fatalf("apply efeitos errado: %q", apply)
	}
	undo, ok := optUndoCommand("efeitos-visuais", optSavedEntry{ID: "efeitos-visuais",
		Values: []optSavedValue{{Name: "VisualFXSetting", Present: true, Kind: "Int32", Int: 1}}})
	if !ok || !strings.Contains(undo, "-Value 1") {
		t.Fatalf("undo efeitos (aparência=1) errado: %q", undo)
	}
	undo, ok = optUndoCommand("efeitos-visuais", optSavedEntry{ID: "efeitos-visuais",
		Values: []optSavedValue{{Name: "VisualFXSetting", Present: false}}})
	if !ok || !strings.Contains(undo, "Remove-ItemProperty") {
		t.Fatalf("undo efeitos (ausente) errado: %q", undo)
	}
	if _, ok := optApplyCommand("nao-existe"); ok {
		t.Error("item desconhecido não pode gerar comando")
	}
}

func TestOptEnergiaESugestoesUndo(t *testing.T) {
	apply, ok := optApplyCommand("energia")
	if !ok || !strings.Contains(apply, optHighPerfGUID) ||
		!strings.Contains(apply, "powercfg /setactive") ||
		!strings.Contains(apply, "powercfg /duplicatescheme") {
		t.Fatalf("apply energia errado: %q", apply)
	}
	undo, ok := optUndoCommand("energia", optSavedEntry{ID: "energia",
		PreviousString: "381b4222-f694-41f0-9685-ff5bb260df2e"})
	if !ok || !strings.Contains(undo, "powercfg /setactive '381b4222-f694-41f0-9685-ff5bb260df2e'") {
		t.Fatalf("undo energia errado: %q", undo)
	}
	if _, ok := optUndoCommand("energia", optSavedEntry{ID: "energia",
		PreviousString: "x'; Remove-Item C:\\"}); ok {
		t.Error("guid inválido não pode virar comando")
	}
	// sugestões: desfazer mexe em todos os valores, cada um como estava
	it, _ := optItemByID("sugestoes")
	entry := optSavedEntry{ID: "sugestoes"}
	for i, s := range it.Reg {
		v := optSavedValue{Name: s.Name, Present: i%2 == 0, Kind: "Int32", Int: 1}
		entry.Values = append(entry.Values, v)
	}
	undo, ok = optUndoCommand("sugestoes", entry)
	if !ok {
		t.Fatal("undo sugestoes devia montar")
	}
	for _, s := range it.Reg {
		if !strings.Contains(undo, s.Name) {
			t.Errorf("undo sugestoes sem %s: %q", s.Name, undo)
		}
	}
	if strings.Count(undo, "Remove-ItemProperty") == 0 ||
		strings.Count(undo, "New-ItemProperty") == 0 {
		t.Errorf("undo sugestoes devia misturar apagar e restaurar: %q", undo)
	}
	// faltando valor guardado = não monta (não desfaz pela metade)
	if _, ok := optUndoCommand("sugestoes", optSavedEntry{ID: "sugestoes"}); ok {
		t.Error("undo sem valores guardados não pode montar")
	}
}

func TestOptParseReadOutput(t *testing.T) {
	out := strings.Join([]string{
		"BUILD=22631",
		"VAL|telemetria|AllowTelemetry|1|Int32|3",
		"VAL|efeitos-visuais|VisualFXSetting|0||",
		"VAL|widgets|TaskbarDa|1|Int32|0",
		"ENERGIA=GUID do Esquema de Energia: 381b4222-f694-41f0-9685-ff5bb260df2e  (Equilibrado)",
		"RESTORE=sim|Último ponto: Antes do WolfTune em 20261226000000.000000-180",
		`STARTUP=[{"name":"Discord","command":"C:\\Discord\\Discord.exe --start-minimized","source":"` +
			optSrcRunHKCU + `","enabled":true},{"name":"Foo.lnk","command":"C:\\Startup\\Foo.lnk.wolftune-off","source":"` +
			optSrcFolderUser + `","enabled":false}]`,
	}, "\n")
	read := optParseReadOutput(out)
	if read.Build != 22631 || optWindowsVersion(read.Build) != "11" {
		t.Errorf("build errado: %d", read.Build)
	}
	if v := read.Values["telemetria|AllowTelemetry"]; !v.Present || v.Int != 3 {
		t.Errorf("telemetria lida errada: %+v", v)
	}
	if v := read.Values["efeitos-visuais|VisualFXSetting"]; v.Present {
		t.Errorf("efeitos devia estar ausente: %+v", v)
	}
	if read.EnergyGUID != "381b4222-f694-41f0-9685-ff5bb260df2e" || read.EnergyName != "Equilibrado" {
		t.Errorf("energia lida errada: %q %q", read.EnergyGUID, read.EnergyName)
	}
	if !read.RestoreAvailable || !strings.Contains(read.RestoreDetail, "Antes do WolfTune") {
		t.Errorf("restore lido errado: %+v", read)
	}
	if len(read.Startup) != 2 || !read.Startup[0].Enabled || read.Startup[1].Enabled ||
		read.Startup[0].Name != "Discord" {
		t.Errorf("startup lido errado: %+v", read.Startup)
	}
	// estados derivados
	tel, _ := optItemByID("telemetria")
	wid, _ := optItemByID("widgets")
	ene, _ := optItemByID("energia")
	if optItemState(tel, read, true) != "ligado" {
		t.Error("telemetria=3 devia estar ligada")
	}
	if optItemState(wid, read, true) != "desligado" {
		t.Error("TaskbarDa=0 devia estar desligado")
	}
	if optItemState(ene, read, true) != "desligado" {
		t.Error("plano equilibrado não é alto desempenho")
	}
	if optItemState(tel, read, false) != "desconhecido" {
		t.Error("sem leitura o estado é desconhecido")
	}
	// saída vazia não quebra e startup vem [] (não null no JSON)
	vazio := optParseReadOutput("")
	if vazio.Startup == nil || len(vazio.Startup) != 0 || vazio.Build != 0 {
		t.Errorf("parse vazio errado: %+v", vazio)
	}
}

func TestOptStartupToggleCommands(t *testing.T) {
	off, ok := optStartupToggleCommand("run-hkcu", "Discord", "", false)
	if !ok || !strings.Contains(off, `WolfTune\StartupBackup\RunHKCU`) ||
		!strings.Contains(off, "Remove-ItemProperty") || !strings.Contains(off, "'Discord'") {
		t.Fatalf("desligar Run errado: %q", off)
	}
	on, ok := optStartupToggleCommand("run-hkcu", "Discord", "", true)
	if !ok || !strings.Contains(on, `CurrentVersion\Run`) ||
		!strings.Contains(on, `StartupBackup\RunHKCU`) {
		t.Fatalf("religar Run errado: %q", on)
	}
	off, ok = optStartupToggleCommand("pasta-usuario", "Foo.lnk", `C:\Startup\Foo.lnk`, false)
	if !ok || !strings.Contains(off, "Foo.lnk.wolftune-off") {
		t.Fatalf("desligar pasta errado: %q", off)
	}
	on, ok = optStartupToggleCommand("pasta-usuario", "Foo.lnk", `C:\Startup\Foo.lnk.wolftune-off`, true)
	if !ok || !strings.Contains(on, "-NewName 'Foo.lnk'") {
		t.Fatalf("religar pasta errado: %q", on)
	}
	if _, ok := optStartupKind("origem-inventada"); ok {
		t.Error("origem desconhecida não pode passar")
	}
	if kind, ok := optStartupKind(optSrcRunHKLM); !ok || kind != "run-hklm" {
		t.Error("rótulo HKLM devia mapear pra run-hklm")
	}
	// nome com aspas é escapado pelo psQuote
	cmd, _ := optStartupToggleCommand("run-hkcu", "O'Brien", "", false)
	if !strings.Contains(cmd, "'O''Brien'") {
		t.Errorf("aspas não escapadas: %q", cmd)
	}
}

func TestOptItemsContrato(t *testing.T) {
	want := map[string]string{"telemetria": "médio", "efeitos-visuais": "baixo",
		"energia": "médio", "segundo-plano": "médio", "widgets": "baixo", "sugestoes": "baixo"}
	items := optItems()
	if len(items) != len(want) {
		t.Fatalf("esperava %d itens, veio %d", len(want), len(items))
	}
	for _, it := range items {
		risk, ok := want[it.ID]
		if !ok {
			t.Errorf("item inesperado: %s", it.ID)
			continue
		}
		if it.Risk != risk {
			t.Errorf("%s risco=%q, quer %q", it.ID, it.Risk, risk)
		}
		if it.Title == "" || it.What == "" || it.Change == "" || it.AppliesTo == "" {
			t.Errorf("%s com campo vazio: %+v", it.ID, it)
		}
		if _, ok := optApplyCommand(it.ID); !ok {
			t.Errorf("%s sem comando de aplicar", it.ID)
		}
	}
}
