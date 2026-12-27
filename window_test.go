package main

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestDecideDisplay(t *testing.T) {
	cases := []struct {
		goos     string
		webview2 bool
		force    bool
		want     displayMode
	}{
		{"windows", true, false, displayWindow},
		{"windows", false, false, displayBrowser}, // sem runtime: reserva
		{"windows", true, true, displayBrowser},   // forcado pelo usuario
		{"linux", true, false, displayBrowser},
		{"darwin", true, false, displayBrowser},
	}
	for _, c := range cases {
		if got := decideDisplay(c.goos, c.webview2, c.force); got != c.want {
			t.Errorf("decideDisplay(%q,%v,%v)=%v, quer %v", c.goos, c.webview2, c.force, got, c.want)
		}
	}
}

func TestIsLocalAppURL(t *testing.T) {
	host := "127.0.0.1:54321"
	if !isLocalAppURL("http://127.0.0.1:54321/?t=abc", host) {
		t.Error("URL do servidor interno devia ser local")
	}
	for _, raw := range []string{
		"http://127.0.0.1:9999/",     // outra porta
		"https://github.com/exemplo", // externo
		"http://localhost:54321/",    // outro host
		"file:///C:/Windows/win.ini", // arquivo
		"javascript:alert(1)",        // script
		"",                           // vazio
	} {
		if isLocalAppURL(raw, host) {
			t.Errorf("%q nao devia ser local", raw)
		}
	}
}

func TestExternalURL(t *testing.T) {
	if u, ok := externalURL("https://github.com/wolfganx"); !ok || u == "" {
		t.Error("https valido devia passar")
	}
	for _, raw := range []string{"file:///etc/passwd", "javascript:alert(1)", "ms-settings:", "", "http://", "ftp://x.com/a"} {
		if _, ok := externalURL(raw); ok {
			t.Errorf("%q devia ser recusado", raw)
		}
	}
}

func TestAppGuardJS(t *testing.T) {
	js := appGuardJS("127.0.0.1:54321")
	for _, want := range []string{"127.0.0.1:54321", "wolftuneOpenExternal", "preventDefault"} {
		if !strings.Contains(js, want) {
			t.Errorf("guard JS sem %q", want)
		}
	}
	// F5 nao pode ser bloqueado: ele nem aparece na lista de atalhos.
	if strings.Contains(js, `"f5"`) {
		t.Error("guard JS nao devia bloquear F5")
	}
}

func TestDecideInstance(t *testing.T) {
	if decideInstance(true, nil) != instanceRun {
		t.Error("mutex livre: esta instancia roda")
	}
	if decideInstance(false, nil) != instanceFocus {
		t.Error("mutex ocupado: foca a janela existente")
	}
	if decideInstance(false, errors.New("falhou")) != instanceRunAnon {
		t.Error("erro no mutex: roda mesmo assim, nunca travar")
	}
}

func TestListenLocalPortaLivre(t *testing.T) {
	ln1, host1, err := listenLocal()
	if err != nil {
		t.Fatal(err)
	}
	defer ln1.Close()
	ln2, host2, err := listenLocal()
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()
	if !strings.HasPrefix(host1, "127.0.0.1:") || host1 == "127.0.0.1:0" {
		t.Errorf("host inesperado: %s", host1)
	}
	if host1 == host2 {
		t.Errorf("duas escutas na mesma porta: %s", host1)
	}
}

func TestParseICOEmbutido(t *testing.T) {
	data, err := os.ReadFile("wolftune.ico")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := parseICO(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 4 {
		t.Fatalf("ico com poucas imagens: %d", len(entries))
	}
	// precisa ter tamanho de barra de tarefas (32) e de janela pequena (16)
	for _, want := range []int{16, 32} {
		e, ok := pickICOEntry(entries, want)
		if !ok || e.Width < want {
			t.Errorf("sem imagem >= %d no ico (pegou %+v)", want, e)
		}
	}
	if _, err := parseICO([]byte("nao e ico")); err == nil {
		t.Error("lixo devia dar erro")
	}
	if _, err := parseICO(nil); err == nil {
		t.Error("vazio devia dar erro")
	}
}

func TestPickICOEntry(t *testing.T) {
	entries := []icoEntry{{Width: 16}, {Width: 32}, {Width: 256}}
	if e, _ := pickICOEntry(entries, 20); e.Width != 32 {
		t.Errorf("quer 20 -> devia pegar 32, pegou %d", e.Width)
	}
	if e, _ := pickICOEntry(entries, 512); e.Width != 256 {
		t.Errorf("quer 512 -> devia pegar a maior (256), pegou %d", e.Width)
	}
	if _, ok := pickICOEntry(nil, 32); ok {
		t.Error("sem entradas devia falhar")
	}
}
