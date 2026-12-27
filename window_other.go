//go:build !windows

package main

// Fora do Windows nao ha WebView2 nem janela propria: a interface
// abre no navegador (reserva), como nas etapas anteriores. E o caminho
// usado nos testes e no smoke test em Linux.

func webview2Available() bool { return false }

func acquireSingleInstance() (instanceAction, func()) {
	return instanceRunAnon, func() {}
}

func focusExistingWindow() bool { return false }

func notifyAlreadyOpen() {}

func notifyFallback() {}

func runWindow(url, localHost string) bool { return false }
