//go:build windows

package main

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
)

// Janela propria do WolfTune via WebView2 (motor do Edge, ja vem no
// Windows 10/11). O servidor interno continua o mesmo; so muda onde a
// interface aparece: janela do programa, nao aba no navegador.

//go:embed wolftune.ico
var wolfIconICO []byte

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procCreateMutexW        = kernel32.NewProc("CreateMutexW")
	procFindWindowW         = user32.NewProc("FindWindowW")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procSendMessageW        = user32.NewProc("SendMessageW")
	procMessageBoxW         = user32.NewProc("MessageBoxW")
	procCreateIconFromResEx = user32.NewProc("CreateIconFromResourceEx")
)

const (
	errorAlreadyExists = 183
	swRestore          = 9
	wmSetIcon          = 0x0080
	iconSmall          = 0
	iconBig            = 1
	mbOKInfo           = 0x00000040 // MB_OK | MB_ICONINFORMATION
	lrDefaultColor     = 0x00000000
)

// webview2Available diz se o runtime WebView2 esta instalado.
// Versao vazia ou erro = nao esta: cai pra reserva no navegador.
func webview2Available() bool {
	version, err := webviewloader.GetInstalledVersion()
	return err == nil && version != ""
}

// acquireSingleInstance tenta pegar o mutex nomeado do WolfTune.
// Devolve a acao decidida e uma funcao pra soltar o mutex no fim.
func acquireSingleInstance() (instanceAction, func()) {
	name, _ := syscall.UTF16PtrFromString(`Local\WolfTune-instancia-unica`)
	handle, _, errno := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return decideInstance(false, errno), func() {}
	}
	release := func() { syscall.CloseHandle(syscall.Handle(handle)) }
	if errno == syscall.Errno(errorAlreadyExists) {
		return decideInstance(false, nil), release
	}
	return decideInstance(true, nil), release
}

// focusExistingWindow traz a janela do WolfTune ja aberta pra frente.
// A classe "webview" e a da biblioteca; o titulo distingue a nossa.
// Tenta por ~2s porque a primeira instancia pode ainda estar abrindo.
func focusExistingWindow() bool {
	class, _ := syscall.UTF16PtrFromString("webview")
	title, _ := syscall.UTF16PtrFromString("WolfTune")
	for i := 0; i < 10; i++ {
		hwnd, _, _ := procFindWindowW.Call(
			uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
		if hwnd != 0 {
			procShowWindow.Call(hwnd, swRestore)
			procSetForegroundWindow.Call(hwnd)
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// notifyAlreadyOpen avisa que ja tem um WolfTune aberto (ex.: na reserva
// do navegador, sem janela pra trazer pra frente).
func notifyAlreadyOpen() {
	text, _ := syscall.UTF16PtrFromString(
		"O WolfTune já está aberto.\n\n" +
			"Procure a janela dele (ou a aba no navegador, se ele abriu na reserva). " +
			"Esta segunda abertura foi fechada pra não rodar dois ao mesmo tempo.")
	title, _ := syscall.UTF16PtrFromString("WolfTune")
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)),
		uintptr(unsafe.Pointer(title)), mbOKInfo)
}

// notifyFallback avisa em linguagem simples que vai abrir no navegador.
func notifyFallback() {
	text, _ := syscall.UTF16PtrFromString(fallbackNotice())
	title, _ := syscall.UTF16PtrFromString("WolfTune")
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)),
		uintptr(unsafe.Pointer(title)), mbOKInfo)
}

// openExternalBrowser abre um link validado no navegador padrao.
func openExternalBrowser(raw string) {
	if u, ok := externalURL(raw); ok {
		exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	}
}

// setWindowIcon poe o icone do lobo na janela (titulo e barra de tarefas)
// a partir do .ico embutido, sem depender do id do recurso no .exe.
func setWindowIcon(hwnd uintptr) {
	entries, err := parseICO(wolfIconICO)
	if err != nil {
		return
	}
	for _, spec := range []struct {
		kind uintptr
		want int
	}{{iconBig, 32}, {iconSmall, 16}} {
		entry, ok := pickICOEntry(entries, spec.want)
		if !ok {
			continue
		}
		img := wolfIconICO[entry.Offset : entry.Offset+entry.Size]
		hicon, _, _ := procCreateIconFromResEx.Call(
			uintptr(unsafe.Pointer(&img[0])), uintptr(len(img)),
			1,          // fIcon = TRUE
			0x00030000, // dwVersion
			uintptr(spec.want), uintptr(spec.want), lrDefaultColor)
		if hicon != 0 {
			procSendMessageW.Call(hwnd, wmSetIcon, spec.kind, hicon)
		}
	}
}

// webviewDataPath guarda o cache do WebView2 na pasta do usuario,
// nao do lado do .exe (que pode estar em Downloads ou pendrive).
func webviewDataPath() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "WolfTune", "WebView2")
}

// runWindow abre a janela propria apontando pro servidor interno e
// bloqueia ate o usuario fechar. Retorna false se a janela nao abriu
// (ai quem chamou cai pra reserva no navegador).
func runWindow(url, localHost string) bool {
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		DataPath:  webviewDataPath(),
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title:  "WolfTune",
			Width:  1280,
			Height: 800,
			Center: true,
			// Grupo de icone do .exe (conferido na secao .rsrc do PE);
			// o WM_SETICON abaixo reforca direto do .ico embutido.
			IconId: 2,
		},
	})
	if w == nil {
		return false
	}
	defer w.Destroy()
	if hwnd := uintptr(w.Window()); hwnd != 0 {
		setWindowIcon(hwnd)
	}
	// Tamanho inicial confortavel, redimensionavel e maximizavel
	// (HintNone mantem WS_THICKFRAME/WS_MAXIMIZEBOX da janela).
	w.SetSize(1280, 800, webview2.HintNone)
	w.SetSize(900, 600, webview2.HintMin)
	w.Bind("wolftuneOpenExternal", func(raw string) { openExternalBrowser(raw) })
	w.Init(appGuardJS(localHost))
	w.Navigate(url)
	w.Run() // volta quando a janela fecha
	return true
}
