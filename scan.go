package main

// Varreduras somente leitura: entradas suspeitas no PC e aparelhos na rede
// local. A varredura em si não desconecta, bloqueia, mata processo nem
// altera configuração — só lê (PowerShell: Get-NetTCPConnection, Get-CimInstance,
// registro, Get-LocalUser, Get-ScheduledTask, Get-NetNeighbor, Get-SmbSession,
// netsh) e explica em linguagem simples. Item sinalizado não é prova de
// invasão; a varredura vê só o momento atual.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- tipos ----------

type scanLevel int

const (
	scanOK scanLevel = iota
	scanCheck
	scanStrange
)

func (l scanLevel) String() string {
	switch l {
	case scanStrange:
		return "ESTRANHO"
	case scanCheck:
		return "CONFERIR"
	default:
		return "OK"
	}
}

type scanFinding struct {
	Level  scanLevel
	Title  string
	Detail string
	Action *scanAction // remoção guiada/orientação; nil em item OK
}

func (f scanFinding) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Level  string      `json:"level"`
		Title  string      `json:"title"`
		Detail string      `json:"detail"`
		Action *scanAction `json:"action,omitempty"`
	}{f.Level.String(), f.Title, f.Detail, f.Action})
}

type scanConn struct {
	Proto  string `json:"Proto"`
	Local  string `json:"Local"`
	Remote string `json:"Remote"`
	State  string `json:"State"`
	PID    int    `json:"PID"`
}

type scanProc struct {
	PID  int    `json:"PID"`
	Name string `json:"Name"`
	Path string `json:"Path"`
}

type scanService struct {
	Name    string `json:"Name"`
	Display string `json:"Display"`
	Path    string `json:"Path"`
}

type scanAutoStart struct {
	Source string `json:"Source"`
	Name   string `json:"Name"`
	Target string `json:"Target"`
}

type scanUser struct {
	Name    string `json:"Name"`
	Enabled bool   `json:"Enabled"`
}

type scanDevice struct {
	IP     string
	MAC    string
	Vendor string
	Name   string
	Role   string // "este PC", "roteador (gateway)" ou ""
}

type scanAdapter struct {
	Name, Description, MAC, IP, Mask, Gateway, DNS string
}

type scanWifi struct {
	Connected          bool
	SSID, Auth, Signal string
	Profiles           []string
}

const scanNote = "Item sinalizado não é prova de invasão: programas legítimos " +
	"(jogos, Discord, atualizadores) às vezes rodam do AppData e aparecem aqui. " +
	"E nada aparecer também não é garantia absoluta. Esta varredura vê só o " +
	"momento atual — ela não prova nem descarta invasão passada de conta " +
	"online, que acontece fora do PC."

// ---------- funções puras: rede ----------

var (
	scanIPRe  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	scanMACRe = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b`)
)

// scanParseNetstat lê a saída de `netstat -ano` (cabeçalho em pt-BR ou inglês).
func scanParseNetstat(out string) []scanConn {
	var conns []scanConn
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		proto := strings.ToUpper(f[0])
		if proto != "TCP" && proto != "UDP" {
			continue
		}
		c := scanConn{Proto: proto, Local: f[1], Remote: f[2]}
		rest := f[3:]
		if proto == "TCP" && len(rest) >= 2 {
			c.State = scanNormState(rest[0])
			c.PID, _ = strconv.Atoi(rest[1])
		} else if len(rest) >= 1 {
			// UDP: sem estado, último campo é o PID
			c.PID, _ = strconv.Atoi(rest[len(rest)-1])
		}
		conns = append(conns, c)
	}
	return conns
}

// scanNormState normaliza o estado TCP: netstat usa ESTABLISHED/LISTENING,
// Get-NetTCPConnection devolve Established/Listen.
func scanNormState(s string) string {
	u := strings.ToUpper(strings.TrimSpace(s))
	if u == "LISTEN" {
		return "LISTENING"
	}
	return u
}

func scanSplitHostPort(s string) (string, string) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") {
		if i := strings.LastIndex(s, "]:"); i >= 0 {
			return s[1:i], s[i+2:]
		}
		return s, ""
	}
	if i := strings.LastIndex(s, ":"); i >= 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

// scanIsExternalIP: IP público da internet (não é rede local, loopback etc.).
func scanIsExternalIP(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() &&
		!ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

func scanIsPrivateIP(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsPrivate()
}

func scanIsAllInterfaces(host string) bool {
	return host == "0.0.0.0" || host == "::" || host == "*" || host == ""
}

func scanIPLess(a, b string) bool {
	ia, ib := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if ia == nil || ib == nil {
		return a < b
	}
	return binary.BigEndian.Uint32(ia) < binary.BigEndian.Uint32(ib)
}

func scanSameSubnet(ip, myIP, mask string) bool {
	a, b, m := net.ParseIP(ip).To4(), net.ParseIP(myIP).To4(), net.ParseIP(mask).To4()
	if a == nil || b == nil {
		return false
	}
	if m == nil {
		m = net.IPv4(255, 255, 255, 0)
	}
	return a.Mask(net.IPMask(m)).Equal(b.Mask(net.IPMask(m)))
}

// scanSubnetHosts lista os IPs varríveis da sub-rede; se a rede for maior que
// /24, usa só a faixa /24 do próprio IP pra varredura não demorar.
func scanSubnetHosts(ipStr, maskStr string) ([]string, string) {
	ip := net.ParseIP(ipStr).To4()
	mask := net.ParseIP(maskStr).To4()
	if ip == nil {
		return nil, "IP inválido"
	}
	if mask == nil {
		mask = net.IP{255, 255, 255, 0}
	}
	ones, _ := net.IPMask(mask).Size()
	note := ""
	if ones < 24 {
		mask = net.IP{255, 255, 255, 0}
		ones = 24
		note = "rede maior que /24: varri só a faixa /24 do teu IP pra não demorar"
	}
	if ones >= 31 {
		return nil, "sub-rede pequena demais pra varrer"
	}
	base := binary.BigEndian.Uint32(ip) & binary.BigEndian.Uint32(mask)
	count := 1 << (32 - ones)
	var hosts []string
	for i := 1; i < count-1; i++ {
		v := base + uint32(i)
		hosts = append(hosts, net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)).String())
	}
	return hosts, note
}

// scanParseARP lê `arp -a` (pt-BR/inglês): um IP + MAC por linha, sem
// broadcast/multicast, ordenado por IP.
func scanParseARP(out string) []scanDevice {
	seen := map[string]bool{}
	var devs []scanDevice
	for _, line := range strings.Split(out, "\n") {
		ip := scanIPRe.FindString(line)
		mac := scanMACRe.FindString(line)
		if ip == "" || mac == "" {
			continue
		}
		mac = scanNormMAC(mac)
		if !scanUsableMAC(mac) || seen[ip] {
			continue
		}
		seen[ip] = true
		devs = append(devs, scanDevice{IP: ip, MAC: mac, Vendor: scanVendorByMAC(mac)})
	}
	sort.Slice(devs, func(i, j int) bool { return scanIPLess(devs[i].IP, devs[j].IP) })
	return devs
}

func scanNormMAC(mac string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(mac), ":", "-"))
}

// scanUsableMAC descarta broadcast e multicast (não são aparelhos).
func scanUsableMAC(mac string) bool {
	m := scanNormMAC(mac)
	if m == "" || m == "FF-FF-FF-FF-FF-FF" || m == "00-00-00-00-00-00" {
		return false
	}
	return !strings.HasPrefix(m, "01-00-5E") && !strings.HasPrefix(m, "33-33-")
}

// scanOUI: fabricante pelo prefixo do MAC (lista embutida dos mais comuns).
var scanOUI = map[string]string{
	"00-03-93": "Apple", "3C-15-C2": "Apple", "F0-18-98": "Apple", "A4-83-E7": "Apple", "DC-A9-04": "Apple",
	"00-12-FB": "Samsung", "5C-3C-27": "Samsung", "8C-77-12": "Samsung", "E8-50-8B": "Samsung", "34-23-BA": "Samsung",
	"64-09-80": "Xiaomi", "28-6C-07": "Xiaomi", "9C-99-A0": "Xiaomi", "F8-A4-5F": "Xiaomi", "50-8F-4C": "Xiaomi",
	"00-1E-75": "LG", "10-68-3F": "LG", "A8-16-B2": "LG",
	"50-C7-BF": "TP-Link", "14-CC-20": "TP-Link", "60-E3-27": "TP-Link", "AC-84-C6": "TP-Link", "30-B5-C2": "TP-Link",
	"00-1B-21": "Intel", "8C-8D-28": "Intel", "A0-C5-89": "Intel", "34-13-E8": "Intel",
	"00-E0-4C": "Realtek", "52-54-00": "Realtek (virtual)",
	"00-15-5D": "Microsoft (virtual/Hyper-V)", "28-18-78": "Microsoft",
	"3C-5A-B4": "Google", "F4-F5-D8": "Google", "54-60-09": "Google",
	"44-65-0D": "Amazon", "68-54-FD": "Amazon", "FC-A1-83": "Amazon",
	"00-18-82": "Huawei", "48-DB-50": "Huawei", "E0-24-7F": "Huawei",
	"00-1E-58": "D-Link", "1C-7E-E5": "D-Link", "C8-BE-19": "D-Link",
	"00-1D-60": "ASUS", "2C-56-DC": "ASUS", "AC-9E-17": "ASUS",
	"00-1B-78": "HP", "3C-D9-2B": "HP", "9C-B6-54": "HP",
	"00-14-22": "Dell", "F8-BC-12": "Dell", "18-03-73": "Dell",
	"00-21-CC": "Lenovo", "54-EE-75": "Lenovo", "8C-16-45": "Lenovo",
	"00-22-4C": "Nintendo", "7C-BB-8A": "Nintendo", "98-B6-E9": "Nintendo",
	"24-0A-C4": "Espressif (aparelho inteligente/IoT)", "30-AE-A4": "Espressif (IoT)", "A4-CF-12": "Espressif (IoT)",
	"5C-CF-7F": "Espressif (IoT)", "18-FE-34": "Espressif (IoT)",
	"00-0C-29": "VMware (virtual)", "00-50-56": "VMware (virtual)", "08-00-27": "VirtualBox (virtual)",
	"B8-27-EB": "Raspberry Pi", "DC-A6-32": "Raspberry Pi", "E4-5F-01": "Raspberry Pi",
	"00-04-4B": "NVIDIA", "48-B0-2D": "NVIDIA",
	"00-1A-66": "Motorola", "78-44-76": "Motorola",
	"FC-EC-DA": "Ubiquiti", "24-A4-3C": "Ubiquiti", "80-2A-A8": "Ubiquiti",
	"00-90-A9": "Western Digital", "00-14-EE": "Western Digital",
	"00-11-32": "Synology (NAS)", "00-08-9B": "QNAP (NAS)",
}

func scanVendorByMAC(mac string) string {
	m := scanNormMAC(mac)
	if len(m) < 8 {
		return ""
	}
	return scanOUI[m[:8]]
}

// scanIsRandomMAC: bit "localmente administrado" ligado — típico de celular
// usando MAC aleatório por privacidade no Wi-Fi.
func scanIsRandomMAC(mac string) bool {
	m := strings.ReplaceAll(scanNormMAC(mac), "-", "")
	if len(m) < 2 {
		return false
	}
	b, err := strconv.ParseUint(m[:2], 16, 8)
	return err == nil && b&0x02 != 0
}

// scanClassifyDevice: próprio PC e roteador são OK; fabricante conhecido ou
// MAC aleatório é só conferir (identificar); sem nada identificado, estranho.
func scanClassifyDevice(d scanDevice) (scanLevel, string) {
	switch d.Role {
	case "este PC":
		return scanOK, "é o teu próprio computador"
	case "roteador (gateway)":
		return scanOK, "é o roteador da casa (gateway)"
	}
	if d.Vendor != "" {
		return scanCheck, "aparelho " + d.Vendor + " na rede — confirma se é da casa (celular, TV, impressora...)"
	}
	if scanIsRandomMAC(d.MAC) {
		return scanCheck, "MAC aleatório, típico de celular com privacidade de Wi-Fi — confirma se é celular da casa"
	}
	if d.Name != "" {
		return scanCheck, "aparelho chamado " + d.Name + " — confirma se reconhece"
	}
	return scanStrange, "aparelho sem fabricante nem nome identificados — vale identificar quem é"
}

// scanParseIpconfig lê `ipconfig /all` em pt-BR ou inglês.
func scanParseIpconfig(out string) []scanAdapter {
	var adapters []scanAdapter
	var cur *scanAdapter
	flush := func() {
		if cur != nil && cur.IP != "" {
			adapters = append(adapters, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		low := strings.ToLower(t)
		if strings.HasSuffix(t, ":") && !strings.Contains(t, ".") &&
			(strings.Contains(low, "adapter") || strings.Contains(low, "adaptador")) {
			flush()
			cur = &scanAdapter{Name: strings.TrimSuffix(t, ":")}
			continue
		}
		if cur == nil {
			continue
		}
		val := ""
		if i := strings.Index(t, ":"); i >= 0 {
			val = strings.TrimSpace(t[i+1:])
		}
		switch {
		case strings.Contains(low, "description") || strings.Contains(low, "descri"):
			if cur.Description == "" {
				cur.Description = val
			}
		case strings.Contains(low, "physical address") || strings.Contains(low, "endereço físico") || strings.Contains(low, "endereco fisico"):
			cur.MAC = scanNormMAC(val)
		case strings.Contains(low, "ipv4") && cur.IP == "":
			cur.IP = scanIPRe.FindString(val)
		case strings.Contains(low, "subnet mask") || strings.Contains(low, "máscara de sub-rede") || strings.Contains(low, "mascara de sub-rede"):
			cur.Mask = scanIPRe.FindString(val)
		case strings.Contains(low, "default gateway") || strings.Contains(low, "gateway padrão") || strings.Contains(low, "gateway padrao"):
			if cur.Gateway == "" {
				cur.Gateway = scanIPRe.FindString(val)
			}
		case strings.Contains(low, "dns servers") || strings.Contains(low, "servidores dns"):
			if cur.DNS == "" {
				cur.DNS = scanIPRe.FindString(val)
			}
		}
	}
	flush()
	return adapters
}

// scanActiveAdapter: primeiro adaptador com IP privado e gateway (a rede da casa).
func scanActiveAdapter(adapters []scanAdapter) *scanAdapter {
	for i := range adapters {
		if scanIsPrivateIP(adapters[i].IP) && adapters[i].Gateway != "" {
			return &adapters[i]
		}
	}
	for i := range adapters {
		if scanIsPrivateIP(adapters[i].IP) {
			return &adapters[i]
		}
	}
	return nil
}

// scanParseWifi lê `netsh wlan show interfaces` + `netsh wlan show profiles`.
func scanParseWifi(ifaces, profiles string) scanWifi {
	var w scanWifi
	for _, line := range strings.Split(ifaces, "\n") {
		t := strings.TrimSpace(line)
		low := strings.ToLower(t)
		val := ""
		if i := strings.Index(t, ":"); i >= 0 {
			val = strings.TrimSpace(t[i+1:])
		}
		switch {
		case strings.HasPrefix(low, "ssid") && !strings.Contains(low, "bssid"):
			w.SSID = val
			w.Connected = val != ""
		case strings.Contains(low, "authentication") || strings.Contains(low, "autentica"):
			w.Auth = val
		case strings.Contains(low, "signal") || strings.Contains(low, "sinal"):
			w.Signal = val
		}
	}
	for _, line := range strings.Split(profiles, "\n") {
		low := strings.ToLower(line)
		if i := strings.Index(line, ":"); i >= 0 &&
			(strings.Contains(low, "profile") || strings.Contains(low, "perfi")) &&
			!strings.Contains(low, "interface") {
			if name := strings.TrimSpace(line[i+1:]); name != "" {
				w.Profiles = append(w.Profiles, name)
			}
		}
	}
	return w
}

func scanWifiOpen(w scanWifi) bool {
	a := strings.ToLower(w.Auth)
	return strings.Contains(a, "open") || strings.Contains(a, "aberta") || strings.Contains(a, "nenhuma")
}

// ---------- funções puras: classificação de executável ----------

func scanNormPath(p string) string {
	p = strings.Trim(strings.TrimSpace(p), `"`)
	return strings.ToLower(strings.ReplaceAll(p, "/", `\`))
}

// scanSuspiciousPathReason devolve o motivo se o caminho é típico de programa
// escondido, ou "" se é uma pasta normal de instalação.
func scanSuspiciousPathReason(p string) string {
	n := scanNormPath(p)
	if n == "" {
		return ""
	}
	switch {
	case strings.Contains(n, `\appdata\local\temp\`), strings.Contains(n, `\windows\temp\`),
		strings.Contains(n, `\temp\`):
		return "roda de pasta temporária (Temp)"
	case strings.Contains(n, `\downloads\`):
		return "roda da pasta Downloads"
	case strings.Contains(n, `\appdata\`):
		return "roda de dentro do AppData"
	case strings.Contains(n, `\programdata\`):
		return "roda de dentro do ProgramData"
	case strings.Contains(n, `\users\public\`):
		return "roda da pasta pública de usuários"
	case strings.HasPrefix(n, `c:\users\`):
		// executável solto no perfil do usuário (ex.: C:\Users\usuario\foo.exe)
		if parts := strings.Split(n, `\`); len(parts) <= 4 {
			return "executável solto na pasta do usuário"
		}
	}
	return ""
}

func scanIsSystemPath(p string) bool {
	n := scanNormPath(p)
	return strings.Contains(n, `\windows\system32\`) ||
		strings.Contains(n, `\windows\syswow64\`) ||
		strings.Contains(n, `\windows\winsxs\`) ||
		strings.Contains(n, `\program files\`) ||
		strings.Contains(n, `\program files (x86)\`)
}

var scanSystemNames = map[string]bool{
	"svchost.exe": true, "csrss.exe": true, "smss.exe": true, "winlogon.exe": true,
	"wininit.exe": true, "lsass.exe": true, "services.exe": true, "spoolsv.exe": true,
	"explorer.exe": true, "dwm.exe": true, "conhost.exe": true, "rundll32.exe": true,
	"taskhostw.exe": true, "ctfmon.exe": true, "searchhost.exe": true, "sihost.exe": true,
	"fontdrvhost.exe": true, "wmiprvse.exe": true, "dllhost.exe": true, "msmpeng.exe": true,
	"securityhealthservice.exe": true, "nissrv.exe": true, "audiodg.exe": true,
	"registry": true, "system": true, "idle": true, "memory compression": true,
}

// scanFakeSystemName: nome de processo do Windows rodando fora da pasta do Windows.
func scanFakeSystemName(name, path string) bool {
	if !scanSystemNames[strings.ToLower(strings.TrimSpace(name))] || path == "" {
		return false // sem caminho conhecido (ex.: System) não dá pra afirmar
	}
	return !strings.Contains(scanNormPath(path), `\windows\`)
}

// scanLooksRandomName: nome tipo "x7k2p9q.exe" — sem vogais ou dígito demais.
func scanLooksRandomName(name string) bool {
	base := strings.ToLower(name)
	if i := strings.LastIndex(base, "."); i >= 0 {
		base = base[:i]
	}
	if len(base) < 6 {
		return false
	}
	vowels, digits, letters := 0, 0, 0
	for _, r := range base {
		switch {
		case strings.ContainsRune("aeiou", r):
			vowels++
			letters++
		case r >= '0' && r <= '9':
			digits++
		case r >= 'a' && r <= 'z':
			letters++
		}
	}
	if letters == 0 {
		return false
	}
	return vowels == 0 || (digits >= 3 && vowels <= 1)
}

func scanIsScriptPath(p string) bool {
	n := scanNormPath(p)
	if i := strings.Index(n, ".exe"); i >= 0 {
		n = n[:i+4] // caminho pode vir com argumentos depois do .exe
	}
	for _, ext := range []string{".bat", ".cmd", ".ps1", ".vbs", ".js", ".jse", ".wsf", ".hta", ".scr"} {
		if strings.HasSuffix(strings.TrimSpace(n), ext) ||
			strings.Contains(n, ext+" ") || strings.Contains(n, ext+`"`) {
			return true
		}
	}
	return false
}

// scanClassifyExecutable junta os sinais de um executável: nome falso de
// sistema = estranho; pasta suspeita = conferir (estranho se tiver rede);
// nome aleatório ou script = conferir. Pasta normal = OK.
func scanClassifyExecutable(name, path string, hasNetwork bool) (scanLevel, []string) {
	var reasons []string
	level := scanOK
	if scanFakeSystemName(name, path) {
		reasons = append(reasons, "usa nome de processo do Windows mas roda fora da pasta do Windows")
		level = scanStrange
	}
	if r := scanSuspiciousPathReason(path); r != "" {
		reasons = append(reasons, r)
		if level < scanCheck {
			level = scanCheck
		}
		if hasNetwork {
			level = scanStrange
			reasons = append(reasons, "e ainda tem conexão de rede ativa")
		}
	}
	if scanLooksRandomName(name) {
		reasons = append(reasons, "nome parece aleatório/gerado")
		if level < scanCheck {
			level = scanCheck
		}
	}
	if scanIsScriptPath(path) {
		reasons = append(reasons, "é um script, não um programa instalado")
		if level < scanCheck {
			level = scanCheck
		}
	}
	return level, reasons
}

// scanFirstToken: primeiro pedaço de um comando (caminho, respeitando aspas).
func scanFirstToken(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s[1:], `"`); i >= 0 {
			return s[1 : 1+i]
		}
	}
	if i := strings.Index(s, " "); i >= 0 {
		return s[:i]
	}
	return s
}

// scanBaseName: nome do arquivo de um caminho Windows (separador \ ou /).
func scanBaseName(p string) string {
	p = strings.Trim(strings.TrimSpace(p), `"`)
	if i := strings.LastIndexAny(p, `\/`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// scanIsServerPort: porta típica de serviço esperando conexão (não efêmera).
func scanIsServerPort(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n > 0 && n < 49152
}

// ---------- resumo / ordenação / JSON ----------

func scanSummary(findings []scanFinding) (ok, conferir, estranho int) {
	for _, f := range findings {
		switch f.Level {
		case scanStrange:
			estranho++
		case scanCheck:
			conferir++
		default:
			ok++
		}
	}
	return
}

// scanSortFindings: estranho primeiro, depois conferir, depois OK.
func scanSortFindings(findings []scanFinding) {
	sort.SliceStable(findings, func(i, j int) bool { return findings[i].Level > findings[j].Level })
}

// scanDecodeList aceita o que o ConvertTo-Json do PowerShell 5.1 produz:
// array, objeto único (lista de 1 item desembrulhada), null ou vazio.
func scanDecodeList[T any](raw json.RawMessage) []T {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return nil
	}
	var list []T
	if err := json.Unmarshal(raw, &list); err == nil {
		return list
	}
	var one T
	if err := json.Unmarshal(raw, &one); err == nil {
		return []T{one}
	}
	return nil
}

// scanSectionErrors: erros de coleta por seção ("smb: acesso negado" etc.).
func scanSectionError(errs []string, section string) string {
	for _, e := range errs {
		if strings.HasPrefix(e, section+":") {
			return strings.TrimSpace(strings.TrimPrefix(e, section+":"))
		}
	}
	return ""
}

// ---------- coleta via PowerShell (somente leitura) ----------

// scanPSConnsProcs: trechos compartilhados dos scripts (conexões + processos).
const scanPSHeader = `$ErrorActionPreference='SilentlyContinue'
$errs=@()
function Sec($name,$sb){ try { & $sb } catch { $script:errs += ($name + ': ' + $_.Exception.Message); @() } }
$tcp = @(Sec 'conexoes' { Get-NetTCPConnection -ErrorAction Stop | Select-Object @{n='Proto';e={'TCP'}},@{n='Local';e={"$($_.LocalAddress):$($_.LocalPort)"}},@{n='Remote';e={"$($_.RemoteAddress):$($_.RemotePort)"}},@{n='State';e={$_.State.ToString()}},@{n='PID';e={$_.OwningProcess}} })
$udp = @(Sec 'conexoes' { Get-NetUDPEndpoint -ErrorAction Stop | Select-Object @{n='Proto';e={'UDP'}},@{n='Local';e={"$($_.LocalAddress):$($_.LocalPort)"}},@{n='Remote';e={'*:*'}},@{n='State';e={''}},@{n='PID';e={$_.OwningProcess}} })
$procs = @(Sec 'processos' { Get-CimInstance Win32_Process -ErrorAction Stop | Select-Object @{n='PID';e={$_.ProcessId}},Name,@{n='Path';e={$_.ExecutablePath}} })
`

const scanPSEntradas = scanPSHeader + `
$svcs = @(Sec 'servicos' { Get-CimInstance Win32_Service -ErrorAction Stop | Where-Object { $_.StartMode -eq 'Auto' -and $_.State -eq 'Running' } | Select-Object Name,@{n='Display';e={$_.DisplayName}},@{n='Path';e={$_.PathName}} })
$auto = @(Sec 'inicializacao' {
  $items = New-Object System.Collections.ArrayList
  $keys = @(
    @{S='Registro HKCU Run';P='HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'},
    @{S='Registro HKCU RunOnce';P='HKCU:\Software\Microsoft\Windows\CurrentVersion\RunOnce'},
    @{S='Registro HKLM Run';P='HKLM:\Software\Microsoft\Windows\CurrentVersion\Run'},
    @{S='Registro HKLM RunOnce';P='HKLM:\Software\Microsoft\Windows\CurrentVersion\RunOnce'},
    @{S='Registro HKLM Run (32 bits)';P='HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Run'})
  foreach ($k in $keys) {
    $p = Get-ItemProperty -Path $k.P -ErrorAction SilentlyContinue
    if ($p) { foreach ($prop in $p.PSObject.Properties) {
      if ($prop.Name -notlike 'PS*') { [void]$items.Add([pscustomobject]@{Source=$k.S;Name=$prop.Name;Target=[string]$prop.Value}) }
    } }
  }
  foreach ($dir in @("$env:APPDATA\Microsoft\Windows\Start Menu\Programs\Startup","$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Startup")) {
    Get-ChildItem -LiteralPath $dir -ErrorAction SilentlyContinue | Where-Object { $_.Name -ne 'desktop.ini' } | ForEach-Object {
      [void]$items.Add([pscustomobject]@{Source='Pasta Startup';Name=$_.Name;Target=$_.FullName})
    }
  }
  Get-ScheduledTask -ErrorAction SilentlyContinue | Where-Object { $_.TaskPath -notlike '\Microsoft\*' -and $_.State -ne 'Disabled' } | ForEach-Object {
    $a = ($_.Actions | ForEach-Object { "$($_.Execute) $($_.Arguments)".Trim() }) -join ' ; '
    [void]$items.Add([pscustomobject]@{Source='Tarefa agendada';Name=($_.TaskPath + $_.TaskName);Target=$a})
  }
  $items
})
$users = @(Sec 'contas' { Get-LocalUser -ErrorAction Stop | Select-Object Name,Enabled })
$admins = @(Sec 'contas' {
  try { Get-LocalGroupMember -Group 'Administradores' -ErrorAction Stop | Select-Object Name }
  catch { Get-LocalGroupMember -Group 'Administrators' -ErrorAction Stop | Select-Object Name }
})
[pscustomobject]@{conns=@($tcp+$udp);procs=$procs;svcs=$svcs;auto=$auto;users=$users;admins=$admins;errors=$errs} | ConvertTo-Json -Depth 5 -Compress`

const scanPSRede = scanPSHeader + `
$vizinhos = @(Sec 'aparelhos' { Get-NetNeighbor -AddressFamily IPv4 -ErrorAction Stop | Where-Object { $_.State -ne 'Unreachable' -and $_.LinkLayerAddress } | Select-Object @{n='IP';e={$_.IPAddress}},@{n='MAC';e={$_.LinkLayerAddress}},@{n='State';e={$_.State.ToString()}} })
$smb = @(Sec 'smb' { Get-SmbSession -ErrorAction Stop | Select-Object ClientComputerName,ClientUserName,NumOpens })
$rdp = -1
try { $rdp = [int](Get-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Terminal Server' -Name fDenyTSConnections -ErrorAction Stop).fDenyTSConnections } catch { $errs += ('rdp: ' + $_.Exception.Message) }
[pscustomobject]@{vizinhos=$vizinhos;conns=@($tcp+$udp);procs=$procs;smb=$smb;rdp=$rdp;errors=$errs} | ConvertTo-Json -Depth 5 -Compress`

const scanPSTextoRede = `$ErrorActionPreference='SilentlyContinue'
ipconfig /all
'@@@WIFI@@@'
netsh wlan show interfaces
'@@@PERFIS@@@'
netsh wlan show profiles`

type scanNeighbor struct {
	IP    string `json:"IP"`
	MAC   string `json:"MAC"`
	State string `json:"State"`
}

type scanSmbSession struct {
	Computer string `json:"ClientComputerName"`
	User     string `json:"ClientUserName"`
	Opens    int    `json:"NumOpens"`
}

func scanByPID(procs []scanProc) map[int]scanProc {
	m := make(map[int]scanProc, len(procs))
	for _, p := range procs {
		m[p.PID] = p
	}
	return m
}

func scanProcLabel(p scanProc, pid int) string {
	if p.Name == "" {
		return fmt.Sprintf("PID %d (processo não identificado)", pid)
	}
	if p.Path != "" {
		return p.Name + " [" + p.Path + "]"
	}
	return p.Name
}

// scanSectionFindings transforma erros de coleta em itens CONFERIR simples.
func scanSectionFindings(errs []string, labels map[string]string) []scanFinding {
	var out []scanFinding
	seen := map[string]bool{}
	for _, e := range errs {
		section, _, _ := strings.Cut(e, ":")
		label, ok := labels[section]
		if !ok || seen[section] {
			continue
		}
		seen[section] = true
		out = append(out, scanFinding{scanCheck,
			"Não consegui ler " + label,
			"Essa parte ficou de fora da varredura (pode ser falta de permissão — rodar como administrador ajuda). Detalhe: " + scanSectionError(errs, section), nil}.withAction(
			orientacaoAction("Parte não lida", "Fecha o WolfTune e abre como administrador, depois varre de novo pra essa parte entrar na análise.")))
	}
	return out
}

// scanListeningFindings avalia as portas em escuta (usado nas duas varreduras).
func scanListeningFindings(conns []scanConn, byPID map[int]scanProc) []scanFinding {
	var out []scanFinding
	seen := map[string]bool{}
	okCount := 0
	for _, c := range conns {
		isListen := c.State == "LISTENING" || (c.Proto == "UDP" && strings.HasSuffix(c.Remote, ":*"))
		if !isListen {
			continue
		}
		host, port := scanSplitHostPort(c.Local)
		key := c.Proto + "|" + port + "|" + strconv.Itoa(c.PID)
		if seen[key] {
			continue
		}
		seen[key] = true
		p := byPID[c.PID]
		scope := "só neste PC"
		if scanIsAllInterfaces(host) {
			scope = "todas as interfaces (a rede inteira pode tentar conectar)"
		}
		level, reasons := scanClassifyExecutable(p.Name, p.Path, true)
		if level == scanOK && scanIsAllInterfaces(host) && p.Path != "" && !scanIsSystemPath(p.Path) {
			level = scanCheck
			reasons = append(reasons, "programa fora das pastas do sistema escutando em todas as interfaces")
		}
		if level > scanOK {
			out = append(out, scanFinding{level,
				fmt.Sprintf("Porta em escuta: %s %s — %s", c.Proto, port, scanProcLabel(p, c.PID)),
				"Esperando conexão em " + scope + ". Motivo: " + strings.Join(reasons, "; ") + ".", nil}.withAction(processoAction(p, "")))
		} else {
			okCount++
		}
	}
	if okCount > 0 {
		out = append(out, scanFinding{scanOK, "Portas em escuta normais",
			fmt.Sprintf("%d porta(s) em escuta de programas em pastas normais (serviços do Windows, jogos, etc.). Isso é o esperado.", okCount), nil})
	}
	if len(out) == 0 {
		out = append(out, scanFinding{scanOK, "Nenhuma porta em escuta",
			"Nenhum programa está esperando conexão de fora agora.", nil})
	}
	return out
}

// ---------- varredura de entradas suspeitas ----------

func scanEntradas() ([]scanFinding, error) {
	if runtime.GOOS != "windows" {
		return nil, fmt.Errorf("esta varredura só funciona no Windows (aqui é só teste, sem coletar nada)")
	}
	out, err := runPS(scanPSEntradas, 120*time.Second)
	if err != nil {
		return nil, fmt.Errorf("não consegui coletar as informações do PC: %v", err)
	}
	var raw struct {
		Conns  json.RawMessage `json:"conns"`
		Procs  json.RawMessage `json:"procs"`
		Svcs   json.RawMessage `json:"svcs"`
		Auto   json.RawMessage `json:"auto"`
		Users  json.RawMessage `json:"users"`
		Admins json.RawMessage `json:"admins"`
		Errors json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, fmt.Errorf("a coleta voltou num formato inesperado e não deu pra interpretar")
	}
	conns := scanDecodeList[scanConn](raw.Conns)
	for i := range conns {
		conns[i].State = scanNormState(conns[i].State)
	}
	procs := scanDecodeList[scanProc](raw.Procs)
	svcs := scanDecodeList[scanService](raw.Svcs)
	autos := scanDecodeList[scanAutoStart](raw.Auto)
	users := scanDecodeList[scanUser](raw.Users)
	adminRows := scanDecodeList[struct {
		Name string `json:"Name"`
	}](raw.Admins)
	errs := scanDecodeList[string](raw.Errors)
	byPID := scanByPID(procs)

	var findings []scanFinding
	arquivoVisto := map[string]bool{}
	addArquivo := func(name, path string, level scanLevel) {
		a := arquivoAction(name, path)
		if a == nil || arquivoVisto[scanNormPath(a.Path)] {
			return
		}
		arquivoVisto[scanNormPath(a.Path)] = true
		findings = append(findings, scanFinding{level,
			"Arquivo suspeito: " + scanBaseName(a.Path),
			"Arquivo em lugar típico de programa escondido: " + a.Path +
				". Marcando, ele vai pra quarentena (não é apagado) e dá pra restaurar.", nil}.withAction(a))
	}
	autoNote := func(p scanProc) string {
		for _, a := range autos {
			if p.Path != "" && scanNormPath(scanFirstToken(a.Target)) == scanNormPath(p.Path) {
				return "Ele também abre junto com o Windows (" + a.Name +
					") — pra tirar da raiz, marque também aquele item de inicialização na lista."
			}
		}
		return ""
	}
	findings = append(findings, scanSectionFindings(errs, map[string]string{
		"conexoes": "as conexões de rede", "processos": "a lista de processos",
		"servicos": "os serviços", "inicializacao": "a inicialização automática",
		"contas": "as contas de usuário",
	})...)

	// 1. Conexões estabelecidas com a internet
	pidsWithNet := map[int]bool{}
	seenExt := map[string]bool{}
	extOK := map[string]bool{}
	extCount := 0
	for _, c := range conns {
		if c.State != "ESTABLISHED" {
			continue
		}
		host, port := scanSplitHostPort(c.Remote)
		if !scanIsExternalIP(host) {
			continue
		}
		pidsWithNet[c.PID] = true
		key := fmt.Sprintf("%d|%s|%s", c.PID, host, port)
		if seenExt[key] {
			continue
		}
		seenExt[key] = true
		extCount++
		p := byPID[c.PID]
		level, reasons := scanClassifyExecutable(p.Name, p.Path, true)
		if level > scanOK {
			findings = append(findings, scanFinding{level,
				fmt.Sprintf("Conexão com a internet: %s → %s:%s", scanProcLabel(p, c.PID), host, port),
				"Motivo: " + strings.Join(reasons, "; ") + ". Confirma se reconhece este programa.", nil}.withAction(processoAction(p, autoNote(p))))
			addArquivo(p.Name, p.Path, level)
		} else if p.Name != "" {
			extOK[p.Name] = true
		}
	}
	if extCount == 0 {
		findings = append(findings, scanFinding{scanOK, "Nenhuma conexão com a internet agora",
			"Nenhum programa está conectado a um IP externo neste momento.", nil})
	} else if len(extOK) > 0 {
		names := make([]string, 0, len(extOK))
		for n := range extOK {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) > 8 {
			names = append(names[:8], "…")
		}
		findings = append(findings, scanFinding{scanOK, "Conexões com a internet de programas conhecidos",
			fmt.Sprintf("Programas em pastas normais conectados agora: %s. Isso é o esperado (navegador, Discord, atualizações).", strings.Join(names, ", ")), nil})
	}

	// 2. Portas em escuta
	findings = append(findings, scanListeningFindings(conns, byPID)...)

	// 3. Processos fora do padrão
	flagged := 0
	for _, p := range procs {
		level, reasons := scanClassifyExecutable(p.Name, p.Path, pidsWithNet[p.PID])
		if level == scanOK {
			continue
		}
		flagged++
		findings = append(findings, scanFinding{level,
			fmt.Sprintf("Processo: %s (PID %d)", scanProcLabel(p, p.PID), p.PID),
			"Motivo: " + strings.Join(reasons, "; ") + ".", nil}.withAction(processoAction(p, autoNote(p))))
		addArquivo(p.Name, p.Path, level)
	}
	if flagged == 0 && len(procs) > 0 {
		findings = append(findings, scanFinding{scanOK, "Processos dentro do padrão",
			fmt.Sprintf("%d processos rodando, nenhum de pasta temporária/AppData/Downloads nem com nome falso de sistema.", len(procs)), nil})
	}

	// 4. Inicialização automática
	autoOK := 0
	for _, a := range autos {
		level, reasons := scanClassifyExecutable(scanBaseName(scanFirstToken(a.Target)), a.Target, false)
		if level > scanOK {
			findings = append(findings, scanFinding{level,
				fmt.Sprintf("Abre junto com o Windows: %s (%s)", a.Name, a.Source),
				"Aponta para: " + a.Target + ". Motivo: " + strings.Join(reasons, "; ") + ".", nil}.withAction(inicializacaoAction(a)))
			addArquivo(scanBaseName(scanFirstToken(a.Target)), a.Target, level)
		} else {
			autoOK++
		}
	}
	if len(autos) == 0 {
		findings = append(findings, scanFinding{scanCheck, "Inicialização automática vazia",
			"Não encontrei nada que abre junto com o Windows — pode ser falta de permissão pra ler. Rodar como administrador mostra tudo.", nil}.withAction(
			orientacaoAction("Inicialização não lida", "Abre o WolfTune como administrador e varre de novo.")))
	} else if autoOK > 0 {
		findings = append(findings, scanFinding{scanOK, "Inicialização automática normal",
			fmt.Sprintf("%d item(ns) abrem junto com o Windows a partir de pastas normais (registro Run, pasta Startup, tarefas agendadas).", autoOK), nil})
	}

	// 5. Serviços automáticos fora das pastas do Windows
	shown := 0
	for _, s := range svcs {
		if scanIsSystemPath(s.Path) {
			continue
		}
		shown++
		level, reasons := scanClassifyExecutable(scanBaseName(scanFirstToken(s.Path)), s.Path, false)
		detail := "Serviço automático rodando fora das pastas do Windows: " + s.Path + "."
		if level > scanOK {
			detail += " Motivo: " + strings.Join(reasons, "; ") + "."
		} else {
			detail += " Pasta normal de programa instalado; só confirma se reconhece."
		}
		f := scanFinding{level, fmt.Sprintf("Serviço: %s (%s)", s.Display, s.Name), detail, nil}
		if level > scanOK {
			f = f.withAction(servicoAction(s))
		}
		findings = append(findings, f)
		if level > scanOK {
			addArquivo(scanBaseName(scanFirstToken(s.Path)), s.Path, level)
		}
	}
	if shown == 0 && len(svcs) > 0 {
		findings = append(findings, scanFinding{scanOK, "Serviços automáticos só do Windows",
			"Nenhum serviço automático rodando fora das pastas do Windows/programas instalados.", nil})
	}

	// 6. Contas locais e administradores
	adminSet := map[string]bool{}
	for _, a := range adminRows {
		adminSet[strings.ToLower(scanBaseName(a.Name))] = true
	}
	known := map[string]bool{
		"administrator": true, "administrador": true, "defaultaccount": true,
		"guest": true, "convidado": true, "wdagutilityaccount": true,
	}
	seenUser := map[string]bool{}
	for _, u := range users {
		low := strings.ToLower(u.Name)
		seenUser[low] = true
		isAdm := adminSet[low]
		switch {
		case isAdm && u.Enabled && !known[low]:
			findings = append(findings, scanFinding{scanCheck,
				"Conta administradora: " + u.Name,
				"Esta conta tem poder total no PC. Confirma se é tua ou de alguém de confiança.", nil}.withAction(
				orientacaoAction("Conta administradora: "+u.Name,
					"O WolfTune NÃO apaga conta automaticamente (perigoso demais: pode te trancar fora do PC). "+
						"Se não reconhece, confere em Configurações do Windows → Contas → Outros usuários, "+
						"e só remove/desativa lá, com calma, depois de confirmar que não é tua nem da família.")))
		case isAdm && !u.Enabled:
			findings = append(findings, scanFinding{scanOK,
				"Conta administradora desativada: " + u.Name,
				"Existe, mas está desativada — não dá pra entrar com ela.", nil})
		case known[low]:
			findings = append(findings, scanFinding{scanOK,
				"Conta padrão do Windows: " + u.Name,
				"Conta que o próprio Windows cria; normal existir.", nil})
		default:
			findings = append(findings, scanFinding{scanOK,
				"Conta de usuário: " + u.Name,
				"Conta comum, sem poder de administrador.", nil})
		}
	}
	// Administrador que não é conta local (ex.: conta Microsoft) também aparece.
	for _, a := range adminRows {
		base := scanBaseName(a.Name)
		low := strings.ToLower(base)
		if seenUser[low] || known[low] {
			continue
		}
		seenUser[low] = true
		findings = append(findings, scanFinding{scanCheck,
			"Conta administradora: " + a.Name,
			"Tem poder total no PC e não é uma conta local comum (pode ser tua conta Microsoft). Confirma se reconhece.", nil}.withAction(
			orientacaoAction("Conta administradora: "+a.Name,
				"O WolfTune NÃO apaga conta automaticamente (perigoso demais). Se não reconhece, "+
					"confere em Configurações do Windows → Contas e na tua conta Microsoft (dispositivos conectados).")))
	}
	if len(users) == 0 && scanSectionError(errs, "contas") == "" {
		findings = append(findings, scanFinding{scanCheck, "Não consegui listar as contas",
			"A lista de contas locais voltou vazia; rodar como administrador costuma resolver.", nil})
	}
	return findings, nil
}

// ---------- varredura de rede local ----------

var scanRemotePrograms = []struct {
	Name     string
	ExeNames []string
	Paths    []string
	What     string
}{
	{"AnyDesk", []string{"anydesk.exe"}, []string{`C:\Program Files (x86)\AnyDesk\AnyDesk.exe`, `C:\Program Files\AnyDesk\AnyDesk.exe`}, "permite outra pessoa ver e controlar teu PC com um código"},
	{"TeamViewer", []string{"teamviewer.exe", "teamviewer_service.exe"}, []string{`C:\Program Files\TeamViewer\TeamViewer.exe`, `C:\Program Files (x86)\TeamViewer\TeamViewer.exe`}, "permite outra pessoa ver e controlar teu PC"},
	{"Radmin VPN", []string{"rvrngui.exe", "radmin.exe", "rserver3.exe"}, []string{`C:\Program Files (x86)\Radmin VPN\RvRvpnGui.exe`}, "cria uma rede virtual privada entre PCs (usado pra jogar junto); sozinho não dá controle do PC"},
	{"RustDesk", []string{"rustdesk.exe"}, []string{`C:\Program Files\RustDesk\rustdesk.exe`}, "permite outra pessoa ver e controlar teu PC"},
	{"Chrome Remote Desktop", []string{"remoting_host.exe"}, []string{`C:\Program Files (x86)\Google\Chrome Remote Desktop\CurrentVersion\remoting_host.exe`}, "permite acessar este PC de outro aparelho pela conta Google"},
}

// scanPingSweep: ping leve e rápido na faixa local, só pra tabela ARP
// enxergar quem está na rede. Não envia nada além de ping.
func scanPingSweep(hosts []string) error {
	if len(hosts) == 0 {
		return nil
	}
	quoted := make([]string, len(hosts))
	for i, h := range hosts {
		quoted[i] = psQuote(h)
	}
	script := `$ips=@(` + strings.Join(quoted, ",") + `)
$tasks = $ips | ForEach-Object { (New-Object System.Net.NetworkInformation.Ping).SendPingAsync($_, 400) }
try { [System.Threading.Tasks.Task]::WaitAll($tasks, 9000) | Out-Null } catch {}
'ok'`
	_, err := runPS(script, 30*time.Second)
	return err
}

// scanReverseNames tenta o nome de cada aparelho na rede local (DNS reverso,
// timeout curto, em paralelo). Falhar é normal: fica sem nome.
func scanReverseNames(devs []scanDevice) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i := range devs {
		if i >= 64 {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
			defer cancel()
			names, err := net.DefaultResolver.LookupAddr(ctx, devs[i].IP)
			if err == nil && len(names) > 0 {
				devs[i].Name = strings.TrimSuffix(names[0], ".")
			}
		}(i)
	}
	wg.Wait()
}

func scanRede() ([]scanFinding, error) {
	if runtime.GOOS != "windows" {
		return nil, fmt.Errorf("esta varredura só funciona no Windows (aqui é só teste, sem coletar nada)")
	}
	var findings []scanFinding

	// Adaptadores + Wi-Fi (texto do ipconfig/netsh)
	texto, textoErr := runPS(scanPSTextoRede, 60*time.Second)
	var adapters []scanAdapter
	var wifi scanWifi
	if textoErr != nil {
		findings = append(findings, scanFinding{scanCheck, "Não consegui ler adaptadores/Wi-Fi",
			"Essa parte ficou de fora. Detalhe: " + textoErr.Error(), nil})
	} else {
		partes := strings.Split(texto, "@@@WIFI@@@")
		adapters = scanParseIpconfig(partes[0])
		if len(partes) > 1 {
			wifiPartes := strings.Split(partes[1], "@@@PERFIS@@@")
			perfis := ""
			if len(wifiPartes) > 1 {
				perfis = wifiPartes[1]
			}
			wifi = scanParseWifi(wifiPartes[0], perfis)
		}
	}
	act := scanActiveAdapter(adapters)
	for _, a := range adapters {
		detail := fmt.Sprintf("IP %s, máscara %s, gateway %s, MAC %s.",
			a.IP, a.Mask, scanOrDash(a.Gateway), scanOrDash(a.MAC))
		if a.Description != "" {
			detail = a.Description + ". " + detail
		}
		if act != nil && a.IP == act.IP {
			detail += " É a conexão principal (rede da casa)."
		}
		findings = append(findings, scanFinding{scanOK, "Adaptador de rede: " + a.Name, detail, nil})
	}
	if len(adapters) == 0 && textoErr == nil {
		findings = append(findings, scanFinding{scanCheck, "Nenhum adaptador com IP",
			"Não encontrei placa de rede com endereço IP — o PC pode estar sem rede agora.", nil})
	}

	// Ping sweep leve pra popular a tabela de vizinhos
	if act != nil {
		hosts, note := scanSubnetHosts(act.IP, act.Mask)
		if note != "" && len(hosts) > 0 {
			findings = append(findings, scanFinding{scanOK, "Faixa varrida", "Nota: " + note + ".", nil})
		}
		if err := scanPingSweep(hosts); err != nil {
			findings = append(findings, scanFinding{scanCheck, "Varredura de ping falhou",
				"A lista de aparelhos pode estar incompleta. Detalhe: " + err.Error(), nil})
		}
	}

	// Aparelhos, conexões, SMB, RDP
	out, err := runPS(scanPSRede, 120*time.Second)
	if err != nil {
		if textoErr != nil {
			return nil, fmt.Errorf("não consegui coletar as informações da rede: %v", err)
		}
		findings = append(findings, scanFinding{scanCheck, "Não consegui ler aparelhos/conexões",
			"Essa parte ficou de fora. Detalhe: " + err.Error(), nil})
		return append(findings, scanWifiFinding(wifi)), nil
	}
	var raw struct {
		Vizinhos json.RawMessage `json:"vizinhos"`
		Conns    json.RawMessage `json:"conns"`
		Procs    json.RawMessage `json:"procs"`
		SMB      json.RawMessage `json:"smb"`
		RDP      int             `json:"rdp"`
		Errors   json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, fmt.Errorf("a coleta voltou num formato inesperado e não deu pra interpretar")
	}
	vizinhos := scanDecodeList[scanNeighbor](raw.Vizinhos)
	conns := scanDecodeList[scanConn](raw.Conns)
	for i := range conns {
		conns[i].State = scanNormState(conns[i].State)
	}
	procs := scanDecodeList[scanProc](raw.Procs)
	smb := scanDecodeList[scanSmbSession](raw.SMB)
	errs := scanDecodeList[string](raw.Errors)
	byPID := scanByPID(procs)

	findings = append(findings, scanSectionFindings(errs, map[string]string{
		"aparelhos": "a tabela de aparelhos da rede", "conexoes": "as conexões de rede",
		"processos": "a lista de processos",
	})...)

	// Aparelhos na rede local
	var devs []scanDevice
	seenIP := map[string]bool{}
	for _, v := range vizinhos {
		mac := scanNormMAC(v.MAC)
		if !scanUsableMAC(mac) || seenIP[v.IP] || !scanIsPrivateIP(v.IP) {
			continue
		}
		if act != nil && !scanSameSubnet(v.IP, act.IP, act.Mask) {
			continue
		}
		seenIP[v.IP] = true
		d := scanDevice{IP: v.IP, MAC: mac, Vendor: scanVendorByMAC(mac)}
		if act != nil && v.IP == act.IP {
			d.Role = "este PC"
		}
		if act != nil && v.IP == act.Gateway {
			d.Role = "roteador (gateway)"
		}
		devs = append(devs, d)
	}
	if act != nil && !seenIP[act.IP] {
		devs = append(devs, scanDevice{IP: act.IP, MAC: act.MAC,
			Vendor: scanVendorByMAC(act.MAC), Role: "este PC"})
	}
	sort.Slice(devs, func(i, j int) bool { return scanIPLess(devs[i].IP, devs[j].IP) })
	scanReverseNames(devs)
	others := 0
	for _, d := range devs {
		if d.Role == "" {
			others++
		}
		level, why := scanClassifyDevice(d)
		label := d.Vendor
		if label == "" {
			if scanIsRandomMAC(d.MAC) {
				label = "MAC aleatório (provável celular)"
			} else {
				label = "fabricante desconhecido"
			}
		}
		title := "Aparelho " + d.IP + " — " + label
		if d.Role != "" {
			title += " (" + d.Role + ")"
		}
		if d.Name != "" {
			title += " — nome: " + d.Name
		}
		f := scanFinding{level, title, "MAC " + d.MAC + ". " + why + ".", nil}
		if level > scanOK {
			f = f.withAction(orientacaoAction(title,
				"Não dá pra remover aparelho dos outros pelo WolfTune. Se não reconhecer: "+
					"confere na página do roteador a lista de aparelhos, troca a senha do Wi-Fi "+
					"e reconecta só os aparelhos da casa. Celular/TV/impressora da casa é normal aparecer."))
		}
		findings = append(findings, f)
	}
	if others == 0 {
		findings = append(findings, scanFinding{scanOK, "Nenhum outro aparelho respondeu",
			"Só este PC (e o roteador) apareceram na rede local agora. Aparelho desligado ou que ignora ping pode não aparecer.", nil})
	}

	// Quem está conectado AO PC (entrada da rede local)
	inbound := 0
	for _, c := range conns {
		if c.State != "ESTABLISHED" {
			continue
		}
		rHost, _ := scanSplitHostPort(c.Remote)
		_, lPort := scanSplitHostPort(c.Local)
		if !scanIsPrivateIP(rHost) || !scanIsServerPort(lPort) {
			continue
		}
		if act != nil && (rHost == act.IP || rHost == act.Gateway) {
			continue
		}
		inbound++
		p := byPID[c.PID]
		level, reasons := scanClassifyExecutable(p.Name, p.Path, true)
		detail := "Um aparelho da rede local está conectado a um serviço deste PC agora."
		if level > scanOK {
			detail += " Motivo extra: " + strings.Join(reasons, "; ") + "."
		} else {
			level = scanCheck
			detail += " Confirma se reconhece quem é (outro PC da casa, celular, TV...)."
		}
		findings = append(findings, scanFinding{level,
			fmt.Sprintf("Conexão de entrada: %s → porta %s (%s)", c.Remote, lPort, scanProcLabel(p, c.PID)),
			detail, nil}.withAction(orientacaoAction("Conexão de entrada da rede local",
			"Identifica quem é esse aparelho (outro PC da casa, celular, TV). Se não reconhecer, "+
				"troca a senha do Wi-Fi e olha a lista de aparelhos no roteador. "+
				"Pra fechar a porta, marca o item de acesso remoto correspondente, se aparecer.")))
	}
	if inbound == 0 {
		findings = append(findings, scanFinding{scanOK, "Ninguém conectado a este PC agora",
			"Nenhum aparelho da rede local está conectado a um serviço deste PC neste momento.", nil})
	}

	// Sessões SMB (pastas compartilhadas)
	if msg := scanSectionError(errs, "smb"); msg != "" {
		findings = append(findings, scanFinding{scanCheck, "Não consegui ver as sessões de compartilhamento",
			"Ver quem está acessando pastas compartilhadas geralmente exige administrador. Detalhe: " + msg, nil})
	} else if len(smb) == 0 {
		findings = append(findings, scanFinding{scanOK, "Nenhuma sessão de compartilhamento",
			"Ninguém está acessando pastas compartilhadas deste PC agora.", nil})
	}
	for _, s := range smb {
		findings = append(findings, scanFinding{scanCheck,
			fmt.Sprintf("Acessando pastas compartilhadas: %s (%s)", s.Computer, s.User),
			fmt.Sprintf("Este aparelho está com %d arquivo(s)/pasta(s) abertos pela rede. Confirma se reconhece.", s.Opens), nil}.withAction(
			orientacaoAction("Acesso a pastas compartilhadas",
				"Se não reconhecer quem está acessando, troca a senha do Wi-Fi e considera desativar "+
					"o compartilhamento de arquivos (item SMB nesta lista, se aparecer) — com desfazer.")))
	}

	// Portas em escuta
	findings = append(findings, scanListeningFindings(conns, byPID)...)

	// Acesso remoto: portas conhecidas
	listening := map[string]scanConn{}
	for _, c := range conns {
		if c.State == "LISTENING" || c.Proto == "UDP" {
			_, port := scanSplitHostPort(c.Local)
			if _, ok := listening[port]; !ok {
				listening[port] = c
			}
		}
	}
	remotePorts := []struct {
		name, port, what, kind string
		level                  scanLevel
	}{
		{"Área de Trabalho Remota (RDP)", "3389", "Se ligado, alguém com tua senha poderia entrar no PC pela rede como se estivesse sentado nele.", "rdp", scanCheck},
		{"Compartilhamento de arquivos (SMB)", "445", "Permite acessar pastas compartilhadas deste PC pela rede local; normal no Windows, atenção se tu não compartilha nada.", "smb", scanCheck},
		{"WinRM (gerenciamento remoto)", "5985", "Usado por administradores de rede pra gerenciar PCs; em PC de casa normalmente fica desligado.", "winrm", scanStrange},
		{"WinRM seguro (HTTPS)", "5986", "Versão segura do gerenciamento remoto; em PC de casa normalmente fica desligado.", "winrm", scanStrange},
	}
	remoteActionSeen := map[string]bool{}
	for _, rp := range remotePorts {
		if c, ok := listening[rp.port]; ok {
			f := scanFinding{rp.level,
				rp.name + " — ATIVO na porta " + rp.port,
				rp.what + " Processo: " + scanProcLabel(byPID[c.PID], c.PID) + ".", nil}
			if !remoteActionSeen[rp.kind] {
				remoteActionSeen[rp.kind] = true
				what := "Desativa " + rp.name + " neste PC. " + rp.what
				if rp.kind == "smb" {
					what += " Se tu compartilha pasta com alguém em casa, isso para de funcionar até desfazer."
				}
				f = f.withAction(remotoAction(rp.kind, rp.name, what, ""))
			}
			findings = append(findings, f)
		} else {
			findings = append(findings, scanFinding{scanOK,
				rp.name + " — desligado",
				"Porta " + rp.port + " fechada. " + rp.what, nil})
		}
	}
	if raw.RDP == 0 {
		f := scanFinding{scanCheck, "RDP permitido no registro",
			"O Windows está configurado pra aceitar Área de Trabalho Remota (fDenyTSConnections=0). Se tu não usa, vale desligar.", nil}
		if !remoteActionSeen["rdp"] {
			f = f.withAction(remotoAction("rdp", "Área de Trabalho Remota (RDP)",
				"Desativa a Área de Trabalho Remota neste PC. Se tu não usa, é o mais seguro.", "0"))
		}
		findings = append(findings, f)
	}

	// Acesso remoto: programas conhecidos
	running := map[string]scanProc{}
	for _, p := range procs {
		running[strings.ToLower(p.Name)] = p
	}
	for _, rp := range scanRemotePrograms {
		found := ""
		runningNow := false
		for _, exe := range rp.ExeNames {
			if p, ok := running[exe]; ok {
				found, runningNow = p.Path, true
				break
			}
		}
		if found == "" {
			for _, path := range rp.Paths {
				if _, err := os.Stat(path); err == nil {
					found = path
					break
				}
			}
		}
		switch {
		case runningNow:
			var act *scanAction
			for _, exe := range rp.ExeNames {
				if p, ok := running[exe]; ok {
					act = processoAction(p, "Isso fecha o programa agora; ele continua instalado.")
					break
				}
			}
			findings = append(findings, scanFinding{scanCheck, rp.Name + " — RODANDO agora",
				"Este programa " + rp.What + ". Caminho: " + found + ". Se não foi tu que abriu, fecha ele e troca as senhas.", nil}.withAction(act))
		case found != "":
			findings = append(findings, scanFinding{scanOK, rp.Name + " — instalado, não está rodando",
				"Este programa " + rp.What + ". Instalado em " + found + ", mas parado agora.", nil})
		default:
			findings = append(findings, scanFinding{scanOK, rp.Name + " — não encontrado",
				"Este programa " + rp.What + ". Não achei ele neste PC.", nil})
		}
	}

	findings = append(findings, scanWifiFinding(wifi))
	return findings, nil
}

func scanWifiFinding(w scanWifi) scanFinding {
	if !w.Connected {
		return scanFinding{scanOK, "Sem Wi-Fi conectado",
			"Pode estar no cabo de rede, ou o Wi-Fi está desligado.", nil}
	}
	detail := fmt.Sprintf("Rede %s, segurança %s, sinal %s.", w.SSID, scanOrDash(w.Auth), scanOrDash(w.Signal))
	if len(w.Profiles) > 0 {
		detail += fmt.Sprintf(" Redes salvas neste PC: %d.", len(w.Profiles))
	}
	if scanWifiOpen(w) {
		return scanFinding{scanStrange, "Wi-Fi aberto, sem senha: " + w.SSID,
			detail + " Qualquer pessoa por perto pode entrar nesta rede.", nil}.withAction(
			orientacaoAction("Wi-Fi sem senha",
				"Coloca senha WPA2/WPA3 no roteador (página do roteador ou app da operadora) "+
					"e reconecta os aparelhos da casa. Rede aberta deixa qualquer vizinho entrar."))
	}
	return scanFinding{scanOK, "Wi-Fi conectado: " + w.SSID, detail, nil}
}

func scanOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ---------- HTTP ----------

func registerScan(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	handler := func(action string, run func() ([]scanFinding, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				json.NewEncoder(w).Encode(map[string]any{"error": "usa POST pra rodar a varredura"})
				return
			}
			findings, err := run()
			if err != nil {
				json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
				return
			}
			if findings == nil {
				findings = []scanFinding{}
			}
			scanSortFindings(findings)
			ok, conferir, estranho := scanSummary(findings)
			recordEvent("Varredura", action,
				fmt.Sprintf("%d OK, %d conferir, %d estranho", ok, conferir, estranho))
			logReport(fmt.Sprintf("Varredura %s: %d OK, %d conferir, %d estranho",
				action, ok, conferir, estranho))
			note := scanNote
			if !isAdmin() {
				note += " Rodando sem administrador: parte da análise pode ficar de fora " +
					"(sessões de compartilhamento e caminho de alguns processos). Pra análise " +
					"completa, fecha e abre o WolfTune como administrador."
			}
			json.NewEncoder(w).Encode(map[string]any{
				"findings": findings,
				"summary":  map[string]int{"ok": ok, "conferir": conferir, "estranho": estranho},
				"note":     note,
			})
		}
	}
	mux.HandleFunc("/api/scan/entradas", auth(handler("Entradas suspeitas", scanEntradas)))
	mux.HandleFunc("/api/scan/rede", auth(handler("Rede local", scanRede)))
}
