package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func TestScanParseNetstat(t *testing.T) {
	out := `
Conexões ativas

  Proto  Endereço local         Endereço externo       Estado           PID
  TCP    192.168.0.10:52341     142.250.79.14:443      ESTABLISHED     8120
  TCP    0.0.0.0:445            0.0.0.0:0              LISTENING       4
  TCP    [::]:3389              [::]:0                 LISTENING       1234
  UDP    0.0.0.0:5353           *:*                                    2048
  linha qualquer sem sentido aqui
`
	conns := scanParseNetstat(out)
	if len(conns) != 4 {
		t.Fatalf("esperava 4 conexões, veio %d: %+v", len(conns), conns)
	}
	if conns[0].State != "ESTABLISHED" || conns[0].PID != 8120 || conns[0].Remote != "142.250.79.14:443" {
		t.Errorf("conexão estabelecida errada: %+v", conns[0])
	}
	if conns[1].State != "LISTENING" || conns[1].PID != 4 {
		t.Errorf("escuta errada: %+v", conns[1])
	}
	if conns[3].Proto != "UDP" || conns[3].PID != 2048 || conns[3].State != "" {
		t.Errorf("UDP errado: %+v", conns[3])
	}
}

func TestScanNormState(t *testing.T) {
	cases := map[string]string{
		"Listen": "LISTENING", "LISTENING": "LISTENING",
		"Established": "ESTABLISHED", "TimeWait": "TIMEWAIT", "": "",
	}
	for in, want := range cases {
		if got := scanNormState(in); got != want {
			t.Errorf("scanNormState(%q)=%q, quer %q", in, got, want)
		}
	}
}

func TestScanParseARP(t *testing.T) {
	out := `
Interface: 192.168.0.10 --- 0x6
  Endereço de Internet  Endereço físico      Tipo
  192.168.0.1           50-c7-bf-11-22-33    dinâmico
  192.168.0.15          3c-15-c2-aa-bb-cc    dinâmico
  192.168.0.15          3c-15-c2-aa-bb-cc    dinâmico
  192.168.0.255         ff-ff-ff-ff-ff-ff    estático
  224.0.0.22            01-00-5e-00-00-16    estático
`
	devs := scanParseARP(out)
	if len(devs) != 2 {
		t.Fatalf("esperava 2 aparelhos, veio %d: %+v", len(devs), devs)
	}
	if devs[0].IP != "192.168.0.1" || devs[0].Vendor != "TP-Link" {
		t.Errorf("roteador errado: %+v", devs[0])
	}
	if devs[1].MAC != "3C-15-C2-AA-BB-CC" || devs[1].Vendor != "Apple" {
		t.Errorf("aparelho Apple errado: %+v", devs[1])
	}
}

func TestScanClassifyExecutable(t *testing.T) {
	cases := []struct {
		name, path string
		net        bool
		want       scanLevel
	}{
		{"svchost.exe", `C:\Windows\System32\svchost.exe`, true, scanOK},
		{"chrome.exe", `C:\Program Files\Google\Chrome\Application\chrome.exe`, true, scanOK},
		{"Discord.exe", `C:\Users\usuario\AppData\Local\Discord\app-1.0\Discord.exe`, false, scanCheck},
		{"Discord.exe", `C:\Users\usuario\AppData\Local\Discord\app-1.0\Discord.exe`, true, scanStrange},
		{"setup.exe", `C:\Users\usuario\AppData\Local\Temp\setup.exe`, false, scanCheck},
		{"jogo.exe", `C:\Users\usuario\Downloads\jogo.exe`, false, scanCheck},
		{"ajudante.exe", `C:\ProgramData\ajudante.exe`, false, scanCheck},
		{"svchost.exe", `C:\Users\usuario\AppData\Roaming\svchost.exe`, false, scanStrange},
		{"explorer.exe", `D:\coisas\explorer.exe`, false, scanStrange},
		{"x7k2p9q.exe", `C:\Program Files\x7k2p9q.exe`, false, scanCheck},
		{"atualiza.bat", `C:\Users\usuario\atualiza.bat`, false, scanCheck},
		{"System", "", true, scanOK},
	}
	for _, c := range cases {
		level, reasons := scanClassifyExecutable(c.name, c.path, c.net)
		if level != c.want {
			t.Errorf("%s em %s (rede=%v): nível %s, quer %s (motivos %v)",
				c.name, c.path, c.net, level, c.want, reasons)
		}
		if c.want > scanOK && len(reasons) == 0 {
			t.Errorf("%s em %s: sinalizado sem motivo", c.name, c.path)
		}
	}
}

func TestScanFakeSystemNameESystemPath(t *testing.T) {
	if !scanFakeSystemName("lsass.exe", `C:\Users\Public\lsass.exe`) {
		t.Error("lsass fora do Windows devia ser nome falso")
	}
	if scanFakeSystemName("lsass.exe", `C:\Windows\System32\lsass.exe`) {
		t.Error("lsass no System32 é legítimo")
	}
	if scanFakeSystemName("chrome.exe", `C:\Users\usuario\chrome.exe`) {
		t.Error("chrome não é nome de sistema")
	}
	if !scanIsSystemPath(`"C:\Program Files (x86)\AnyDesk\AnyDesk.exe" --service`) {
		t.Error("Program Files (x86) devia ser pasta de sistema")
	}
	if scanIsSystemPath(`C:\Users\usuario\AppData\Local\Temp\x.exe`) {
		t.Error("Temp não é pasta de sistema")
	}
}

func TestScanVendorByMAC(t *testing.T) {
	cases := map[string]string{
		"3C-15-C2-11-22-33": "Apple",
		"5c:3c:27:11:22:33": "Samsung",
		"64-09-80-11-22-33": "Xiaomi",
		"50-C7-BF-11-22-33": "TP-Link",
		"8C-8D-28-11-22-33": "Intel",
		"00-E0-4C-11-22-33": "Realtek",
		"24-0A-C4-11-22-33": "Espressif (aparelho inteligente/IoT)",
		"02-11-22-33-44-55": "",
		"lixo":              "",
	}
	for mac, want := range cases {
		if got := scanVendorByMAC(mac); got != want {
			t.Errorf("scanVendorByMAC(%q)=%q, quer %q", mac, got, want)
		}
	}
}

func TestScanIsRandomMAC(t *testing.T) {
	// bit localmente administrado (0x02 do primeiro octeto) = MAC aleatório
	for _, mac := range []string{"02-11-22-33-44-55", "3E-AA-BB-CC-DD-EE", "da:a1:19:00:00:01"} {
		if !scanIsRandomMAC(mac) {
			t.Errorf("%s devia ser MAC aleatório", mac)
		}
	}
	for _, mac := range []string{"3C-15-C2-11-22-33", "50-C7-BF-11-22-33", "00-E0-4C-11-22-33", ""} {
		if scanIsRandomMAC(mac) {
			t.Errorf("%s não devia ser MAC aleatório", mac)
		}
	}
}

func TestScanIPPrivadoVsExterno(t *testing.T) {
	privados := []string{"192.168.0.10", "10.0.0.5", "172.16.3.4", "172.31.255.1"}
	for _, ip := range privados {
		if !scanIsPrivateIP(ip) || scanIsExternalIP(ip) {
			t.Errorf("%s devia ser privado e não externo", ip)
		}
	}
	externos := []string{"8.8.8.8", "142.250.79.14", "1.1.1.1"}
	for _, ip := range externos {
		if !scanIsExternalIP(ip) || scanIsPrivateIP(ip) {
			t.Errorf("%s devia ser externo e não privado", ip)
		}
	}
	for _, ip := range []string{"127.0.0.1", "169.254.1.1", "0.0.0.0", "não-é-ip", ""} {
		if scanIsExternalIP(ip) {
			t.Errorf("%q não devia ser externo", ip)
		}
	}
}

func TestScanSubnetHosts(t *testing.T) {
	hosts, note := scanSubnetHosts("192.168.0.10", "255.255.255.0")
	if len(hosts) != 254 || hosts[0] != "192.168.0.1" || hosts[253] != "192.168.0.254" || note != "" {
		t.Errorf("/24 errado: %d hosts, nota %q", len(hosts), note)
	}
	hosts, note = scanSubnetHosts("10.0.5.10", "255.255.0.0")
	if len(hosts) != 254 || hosts[0] != "10.0.5.1" || note == "" {
		t.Errorf("/16 devia virar /24 com nota: %d hosts, nota %q", len(hosts), note)
	}
	hosts, _ = scanSubnetHosts("192.168.0.130", "255.255.255.128")
	if len(hosts) != 126 || hosts[0] != "192.168.0.129" {
		t.Errorf("/25 errado: %d hosts, primeiro %v", len(hosts), hosts)
	}
	if hosts, _ := scanSubnetHosts("lixo", "255.255.255.0"); hosts != nil {
		t.Error("IP inválido devia devolver nil")
	}
	if hosts, _ := scanSubnetHosts("192.168.0.10", "255.255.255.254"); hosts != nil {
		t.Error("/31 devia devolver nil")
	}
	if !scanSameSubnet("192.168.0.20", "192.168.0.10", "255.255.255.0") {
		t.Error("mesma /24 devia ser mesma sub-rede")
	}
	if scanSameSubnet("192.168.1.20", "192.168.0.10", "255.255.255.0") {
		t.Error("/24 diferente não é mesma sub-rede")
	}
}

func TestScanParseIpconfig(t *testing.T) {
	out := `
Configuração de IP do Windows

Adaptador Ethernet Ethernet:

   Descrição . . . . . . . . . . . . . . . : Realtek PCIe GbE Family Controller
   Endereço Físico . . . . . . . . . . . . : 00-E0-4C-11-22-33
   Endereço IPv4. . . . . . . . . . . . . . : 192.168.0.10(Preferencial)
   Máscara de Sub-rede . . . . . . . . . . : 255.255.255.0
   Gateway Padrão. . . . . . . . . . . . . : 192.168.0.1
   Servidores DNS. . . . . . . . . . . . . : 192.168.0.1

Adaptador de Rede sem Fio Wi-Fi:

   Descrição . . . . . . . . . . . . . . . : Intel(R) Wi-Fi 6 AX200
   Endereço Físico . . . . . . . . . . . . : 8C-8D-28-44-55-66
   Endereço IPv4. . . . . . . . . . . . . . : 192.168.0.11(Preferencial)
   Máscara de Sub-rede . . . . . . . . . . : 255.255.255.0
   Gateway Padrão. . . . . . . . . . . . . :
`
	adapters := scanParseIpconfig(out)
	if len(adapters) != 2 {
		t.Fatalf("esperava 2 adaptadores, veio %d: %+v", len(adapters), adapters)
	}
	a := adapters[0]
	if a.IP != "192.168.0.10" || a.Mask != "255.255.255.0" || a.Gateway != "192.168.0.1" ||
		a.MAC != "00-E0-4C-11-22-33" || a.DNS != "192.168.0.1" {
		t.Errorf("adaptador cabeado errado: %+v", a)
	}
	act := scanActiveAdapter(adapters)
	if act == nil || act.IP != "192.168.0.10" {
		t.Errorf("adaptador ativo devia ser o com gateway: %+v", act)
	}
}

func TestScanParseWifi(t *testing.T) {
	ifaces := `
Há 1 interface no sistema:

    Nome                   : Wi-Fi
    SSID                   : Casa_5G
    BSSID                  : 50:c7:bf:11:22:33
    Autenticação           : WPA2-Pessoal
    Sinal                  : 87%
`
	perfis := `
Perfis na interface Wi-Fi:

    Todos os Perfis de Usuário : Casa_5G
    Todos os Perfis de Usuário : Vizinho
`
	w := scanParseWifi(ifaces, perfis)
	if !w.Connected || w.SSID != "Casa_5G" || w.Signal != "87%" {
		t.Errorf("wifi errado: %+v", w)
	}
	if len(w.Profiles) != 2 {
		t.Errorf("esperava 2 perfis: %+v", w.Profiles)
	}
	if scanWifiOpen(w) {
		t.Error("WPA2 não é rede aberta")
	}
	aberta := scanParseWifi("    SSID : Cafe\n    Autenticação : Aberta\n", "")
	if !scanWifiOpen(aberta) {
		t.Error("rede 'Aberta' devia ser detectada como aberta")
	}
	if scanParseWifi("não há interface sem fio", "").Connected {
		t.Error("sem SSID não é conectado")
	}
}

func TestScanClassifyDevice(t *testing.T) {
	cases := []struct {
		dev  scanDevice
		want scanLevel
	}{
		{scanDevice{IP: "192.168.0.10", Role: "este PC"}, scanOK},
		{scanDevice{IP: "192.168.0.1", Role: "roteador (gateway)", Vendor: "TP-Link"}, scanOK},
		{scanDevice{IP: "192.168.0.15", MAC: "3C-15-C2-11-22-33", Vendor: "Apple"}, scanCheck},
		{scanDevice{IP: "192.168.0.16", MAC: "02-11-22-33-44-55"}, scanCheck},
		{scanDevice{IP: "192.168.0.17", MAC: "00-11-22-33-44-55", Name: "impressora"}, scanCheck},
		{scanDevice{IP: "192.168.0.18", MAC: "00-11-22-33-44-55"}, scanStrange},
	}
	for _, c := range cases {
		level, why := scanClassifyDevice(c.dev)
		if level != c.want {
			t.Errorf("%+v: nível %s, quer %s", c.dev, level, c.want)
		}
		if why == "" {
			t.Errorf("%+v: sem explicação", c.dev)
		}
	}
}

func TestScanSplitHostPort(t *testing.T) {
	cases := map[string][2]string{
		"192.168.0.10:443": {"192.168.0.10", "443"},
		"[fe80::1]:3389":   {"fe80::1", "3389"},
		"*:*":              {"*", "*"},
		"sem-porta":        {"sem-porta", ""},
	}
	for in, want := range cases {
		host, port := scanSplitHostPort(in)
		if host != want[0] || port != want[1] {
			t.Errorf("scanSplitHostPort(%q)=(%q,%q), quer %v", in, host, port, want)
		}
	}
}

func TestScanDecodeList(t *testing.T) {
	if got := scanDecodeList[scanProc](json.RawMessage(`[{"PID":1,"Name":"a.exe","Path":"C:\\a.exe"}]`)); len(got) != 1 || got[0].PID != 1 {
		t.Errorf("array: %+v", got)
	}
	if got := scanDecodeList[scanProc](json.RawMessage(`{"PID":2,"Name":"b.exe","Path":""}`)); len(got) != 1 || got[0].Name != "b.exe" {
		t.Errorf("objeto único: %+v", got)
	}
	for _, raw := range []string{"null", "", "[]"} {
		if got := scanDecodeList[scanProc](json.RawMessage(raw)); len(got) != 0 {
			t.Errorf("%q devia ser vazio: %+v", raw, got)
		}
	}
	if got := scanDecodeList[string](json.RawMessage(`"smb: acesso negado"`)); len(got) != 1 {
		t.Errorf("string única: %+v", got)
	}
}

func TestScanSummarySortEJSON(t *testing.T) {
	findings := []scanFinding{
		{scanOK, "tudo certo", "detalhe", nil},
		{scanStrange, "estranho", "detalhe", nil},
		{scanCheck, "conferir", "detalhe", nil},
		{scanOK, "outro ok", "detalhe", nil},
	}
	ok, conferir, estranho := scanSummary(findings)
	if ok != 2 || conferir != 1 || estranho != 1 {
		t.Errorf("resumo errado: %d %d %d", ok, conferir, estranho)
	}
	scanSortFindings(findings)
	if findings[0].Level != scanStrange || findings[1].Level != scanCheck || findings[3].Level != scanOK {
		t.Errorf("ordenação errada: %+v", findings)
	}
	b, err := json.Marshal(findings[0])
	if err != nil || !strings.Contains(string(b), `"level":"ESTRANHO"`) ||
		!strings.Contains(string(b), `"title":"estranho"`) {
		t.Errorf("JSON do finding errado: %s (%v)", b, err)
	}
}

func TestScanHandlersForaDoWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Windows a varredura roda de verdade")
	}
	mux := http.NewServeMux()
	registerScan(mux, func(h http.HandlerFunc) http.HandlerFunc { return h })
	for _, path := range []string{"/api/scan/entradas", "/api/scan/rede"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: resposta não é JSON: %s", path, rec.Body)
		}
		if msg, _ := body["error"].(string); !strings.Contains(msg, "Windows") {
			t.Errorf("%s: esperava erro simples sobre Windows, veio %v", path, body)
		}
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s GET: esperava 405, veio %d", path, rec.Code)
		}
	}
}
