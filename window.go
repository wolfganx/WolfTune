package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Janela propria (WebView2) em vez de aba no navegador.
// A logica pura fica aqui, testavel sem Windows; a parte Win32/WebView2
// fica em window_windows.go e a reserva em window_other.go.

type displayMode int

const (
	displayBrowser displayMode = iota // reserva: abre no navegador padrao
	displayWindow                     // janela propria do WolfTune
)

// decideDisplay escolhe janela propria so no Windows com runtime WebView2
// presente e sem o usuario forcar o navegador (WOLFTUNE_NAVEGADOR=1).
// Qualquer duvida cai pra reserva: nunca ficar sem abrir.
func decideDisplay(goos string, webview2Available, forceBrowser bool) displayMode {
	if goos != "windows" || forceBrowser || !webview2Available {
		return displayBrowser
	}
	return displayWindow
}

// fallbackNotice e o aviso em linguagem simples quando a janela propria
// nao pode abrir e o WolfTune cai pro navegador.
func fallbackNotice() string {
	return "O WolfTune não conseguiu abrir a janela própria neste Windows " +
		"(falta o componente WebView2, comum em Windows antigo ou sem o Edge atualizado).\n\n" +
		"Ele vai abrir no seu navegador, como antes — todas as funções continuam iguais. " +
		"Pra fechar, use o botão Fechar dentro do WolfTune."
}

// isLocalAppURL diz se a URL pertence ao servidor interno do WolfTune
// (127.0.0.1 na porta desta sessao). So essas carregam dentro da janela.
func isLocalAppURL(raw, localHost string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return false
	}
	return u.Host == localHost
}

// externalURL valida um link que sairia da janela: so http/https com host.
// Qualquer outra coisa (file:, javascript:, vazio) e recusada.
func externalURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	return u.String(), true
}

// appGuardJS e injetado na janela pra ela se comportar como app:
// link externo abre no navegador padrao (via funcao ligada wolftuneOpenExternal),
// atalhos de aba do navegador sao bloqueados, F5 (recarregar) continua valendo.
func appGuardJS(localHost string) string {
	return fmt.Sprintf(`(function(){
var localHost=%q;
document.addEventListener("click",function(e){
  var a=e.target.closest?e.target.closest("a[href]"):null;
  if(!a)return;
  try{
    var u=new URL(a.href);
    if(u.protocol==="http:"&&u.host===localHost)return;
    if(u.protocol==="http:"||u.protocol==="https:"){
      e.preventDefault();
      if(window.wolftuneOpenExternal)window.wolftuneOpenExternal(u.href);
    }else{
      e.preventDefault();
    }
  }catch(err){}
},true);
document.addEventListener("keydown",function(e){
  var k=(e.key||"").toLowerCase();
  if((e.ctrlKey||e.metaKey)&&["w","t","n","l","p","s","u"].indexOf(k)>=0){
    e.preventDefault();e.stopPropagation();
  }
},true);
})();`, localHost)
}

// --- instancia unica (decisao pura; o mutex Win32 fica em window_windows.go) ---

type instanceAction int

const (
	instanceRun     instanceAction = iota // nenhuma outra aberta: esta roda
	instanceFocus                         // ja tem uma: traz a janela pra frente e fecha esta
	instanceRunAnon                       // nao deu pra saber: roda mesmo assim (nunca travar)
)

// decideInstance traduz o resultado da tentativa de pegar o mutex nomeado.
func decideInstance(mutexAcquired bool, mutexErr error) instanceAction {
	if mutexErr != nil {
		return instanceRunAnon
	}
	if mutexAcquired {
		return instanceRun
	}
	return instanceFocus
}

// --- porta livre do servidor interno ---

// listenLocal abre o servidor interno numa porta livre so neste PC
// e devolve o endereco "127.0.0.1:porta" escolhido pelo sistema.
func listenLocal() (net.Listener, string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	host := ln.Addr().String()
	if !strings.HasPrefix(host, "127.0.0.1:") {
		ln.Close()
		return nil, "", fmt.Errorf("endereco local inesperado: %s", host)
	}
	return ln, host, nil
}

// --- icone .ico embutido (parse puro; criar o HICON e Win32) ---

type icoEntry struct {
	Width  int // 256 quando o byte vale 0
	Offset int
	Size   int
}

// parseICO le o diretorio de um arquivo .ico e lista as imagens dele.
func parseICO(data []byte) ([]icoEntry, error) {
	if len(data) < 6 {
		return nil, errors.New("ico curto demais")
	}
	if binary.LittleEndian.Uint16(data[0:2]) != 0 || binary.LittleEndian.Uint16(data[2:4]) != 1 {
		return nil, errors.New("nao e um arquivo .ico")
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count == 0 || len(data) < 6+16*count {
		return nil, errors.New("ico sem imagens")
	}
	var out []icoEntry
	for i := 0; i < count; i++ {
		e := data[6+16*i : 6+16*(i+1)]
		w := int(e[0])
		if w == 0 {
			w = 256
		}
		size := int(binary.LittleEndian.Uint32(e[8:12]))
		offset := int(binary.LittleEndian.Uint32(e[12:16]))
		if offset < 0 || size <= 0 || offset+size > len(data) {
			return nil, errors.New("imagem do ico fora do arquivo")
		}
		out = append(out, icoEntry{Width: w, Offset: offset, Size: size})
	}
	return out, nil
}

// pickICOEntry escolhe a imagem de tamanho mais perto do desejado
// (prefere a menor que ainda cobre o tamanho; senao a maior que houver).
func pickICOEntry(entries []icoEntry, want int) (icoEntry, bool) {
	var best icoEntry
	found := false
	for _, e := range entries {
		if e.Width >= want && (!found || e.Width < best.Width) {
			best, found = e, true
		}
	}
	if found {
		return best, true
	}
	for _, e := range entries {
		if !found || e.Width > best.Width {
			best, found = e, true
		}
	}
	return best, found
}
