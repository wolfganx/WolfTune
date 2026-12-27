package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"time"
)

// Saude do PC: somente leitura, numeros claros.
func registerHealth(mux *http.ServeMux, auth func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("/api/healthpc", auth(func(w http.ResponseWriter, r *http.Request) {
		free, total := freeSpace("C:")
		out := map[string]any{
			"diskFree": fmtSize(int64(free)), "diskTotal": fmtSize(int64(total)),
			"admin": isAdmin(), "os": runtime.GOOS,
		}
		if total > 0 {
			out["diskFreePct"] = fmt.Sprintf("%.0f%%", float64(free)*100/float64(total))
		}
		ps := `$os=Get-CimInstance Win32_OperatingSystem; $cpu=Get-CimInstance Win32_Processor | Select-Object -First 1; ` +
			`$up=(Get-Date)-$os.LastBootUpTime; ` +
			`[PSCustomObject]@{ramTotalGB=[math]::Round($os.TotalVisibleMemorySize/1MB,1); ` +
			`ramUsedGB=[math]::Round(($os.TotalVisibleMemorySize-$os.FreePhysicalMemory)/1MB,1); ` +
			`cpu=$cpu.Name.Trim(); cpuLoad=$cpu.LoadPercentage; ` +
			`uptimeHoras=[math]::Round($up.TotalHours,1); windows=$os.Caption} | ConvertTo-Json -Compress`
		if s, err := runPS(ps, 30*time.Second); err == nil {
			var m map[string]any
			if json.Unmarshal([]byte(s), &m) == nil {
				for k, v := range m {
					out[k] = v
				}
			}
		} else {
			out["note"] = "RAM/CPU/tempo ligado só aparecem rodando no Windows."
		}
		smart := `Get-PhysicalDisk | ForEach-Object { $d=$_; $r=$d | Get-StorageReliabilityCounter -ErrorAction SilentlyContinue; ` +
			`[PSCustomObject]@{Disco=$d.FriendlyName; Tipo=$d.MediaType; Saude=$d.HealthStatus; ` +
			`TamanhoGB=[math]::Round($d.Size/1GB); Temperatura=$r.Temperature; Desgaste=$r.Wear; HorasLigado=$r.PowerOnHours} } | Format-List | Out-String -Width 200`
		if s, err := runPS(smart, 30*time.Second); err == nil && s != "" {
			out["smart"] = s
		} else {
			out["smart"] = "Saúde SMART não acessível agora (alguns SSDs não expõem, ou precisa rodar como administrador)."
		}
		json.NewEncoder(w).Encode(out)
	}))
}
