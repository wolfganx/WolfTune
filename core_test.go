package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFmtSize(t *testing.T) {
	cases := map[int64]string{0: "0.00 B", 512: "512.00 B", 1024: "1.00 KB",
		1536: "1.50 KB", 1024 * 1024: "1.00 MB", 3 * 1024 * 1024 * 1024: "3.00 GB"}
	for in, want := range cases {
		if got := fmtSize(in); got != want {
			t.Errorf("fmtSize(%d)=%q, quer %q", in, got, want)
		}
	}
}

func TestClassifyRisk(t *testing.T) {
	if classifyRisk(DeepItem{Safe: true}) != "seguro" {
		t.Error("cache seguro devia ser seguro")
	}
	if classifyRisk(DeepItem{Safe: false}) != "conferir" {
		t.Error("nao-seguro devia ser conferir")
	}
	for _, act := range []string{"windowsold", "hibernate", "restore", "windowsupdate"} {
		if classifyRisk(DeepItem{Act: act, Safe: true}) != "sistema" {
			t.Errorf("act %s devia ser sistema mesmo se Safe", act)
		}
	}
	if classifyRisk(DeepItem{Act: "recycle"}) != "conferir" {
		t.Error("lixeira devia ser conferir")
	}
}

func TestCategoryTotalsEEstimate(t *testing.T) {
	items := []DeepItem{
		{Name: "cache", Size: 100, Safe: true},
		{Name: "lixeira", Size: 50, Act: "recycle"},
		{Name: "winold", Size: 1000, Act: "windowsold"},
	}
	tot := categoryTotals(items)
	if tot["seguro"] != 100 || tot["conferir"] != 50 || tot["sistema"] != 1000 {
		t.Errorf("totais errados: %v", tot)
	}
	if got := selectedEstimate(items, map[int]bool{0: true, 2: true}); got != 1100 {
		t.Errorf("estimativa=%d, quer 1100", got)
	}
	if got := selectedEstimate(items, map[int]bool{}); got != 0 {
		t.Errorf("estimativa vazia=%d, quer 0", got)
	}
}

// Fixture descartavel: pastas aninhadas, somente-leitura, pasta vazia,
// symlink para fora (nao pode apagar o alvo) e item que nao deve ser tocado.
func TestForceRemovePathFixture(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "nao-tocar.txt")
	os.WriteFile(keep, []byte("fica"), 0644)
	outside := filepath.Join(root, "fora")
	os.MkdirAll(outside, 0755)
	os.WriteFile(filepath.Join(outside, "alvo.txt"), []byte("alvo"), 0644)

	target := filepath.Join(root, "cache")
	os.MkdirAll(filepath.Join(target, "a", "b"), 0755)
	os.MkdirAll(filepath.Join(target, "vazia"), 0755)
	os.WriteFile(filepath.Join(target, "a", "x.bin"), make([]byte, 1000), 0644)
	ro := filepath.Join(target, "a", "b", "readonly.bin")
	os.WriteFile(ro, make([]byte, 2000), 0444)
	os.Symlink(outside, filepath.Join(target, "link-fora"))

	before := remainingSize([]string{target})
	if before != 3000 {
		t.Fatalf("antes=%d, quer 3000", before)
	}
	freed, ok, fail := forceRemovePath(target)
	if fail != 0 || ok == 0 {
		t.Fatalf("ok=%d fail=%d", ok, fail)
	}
	if freed != 3000 {
		t.Errorf("liberado=%d, quer 3000", freed)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Error("pasta alvo devia ter sumido de verdade")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("item fora do alvo foi tocado")
	}
	if _, err := os.Stat(filepath.Join(outside, "alvo.txt")); err != nil {
		t.Error("symlink apagou o alvo externo")
	}
	if after := remainingSize([]string{target}); after != 0 {
		t.Errorf("depois=%d, quer 0", after)
	}
}

// Um item que falha nao pode parar os demais: deleteContents com um caminho
// inexistente no meio + pastas reais dos dois lados.
func TestDeleteContentsContinuaAposFalha(t *testing.T) {
	root := t.TempDir()
	d1 := filepath.Join(root, "c1")
	d2 := filepath.Join(root, "c2")
	for _, d := range []string{d1, d2} {
		os.MkdirAll(d, 0755)
		os.WriteFile(filepath.Join(d, "f.bin"), make([]byte, 500), 0644)
	}
	freed, _, _ := deleteContents([]string{d1, filepath.Join(root, "nao-existe"), d2})
	if freed != 1000 {
		t.Errorf("liberado=%d, quer 1000 (os dois lados da falha)", freed)
	}
	for _, d := range []string{d1, d2} {
		if rem := remainingSize([]string{d}); rem != 0 {
			t.Errorf("%s restou %d", d, rem)
		}
		if _, err := os.Stat(d); err != nil {
			t.Errorf("pasta %s devia continuar existindo (so o conteudo sai)", d)
		}
	}
}

// Dry-run resolve sem apagar e sem consumir o id.
func TestDryRunNaoApagaNemConsome(t *testing.T) {
	id := registerAct(DeepItem{Name: "Cache teste", Size: 2048, Safe: true, Paths: []string{"/tmp/x"}})
	rows, total := dryRunRows([]string{id})
	if len(rows) != 1 || total != 2048 || rows[0].Risk != "seguro" {
		t.Fatalf("rows=%v total=%d", rows, total)
	}
	rows2, _ := dryRunRows([]string{id})
	if len(rows2) != 1 {
		t.Error("dry-run consumiu o id; a simulacao tem que ser repetivel")
	}
}
