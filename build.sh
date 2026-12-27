#!/bin/sh
# Build reproduzivel do WolfTune (Windows x64, janela propria sem CMD).
# Requer Go instalado. O rsrc (go install github.com/akavel/rsrc@latest)
# embute o manifesto de administrador e o icone no .exe; sem ele o build
# continua, mas o .exe sai sem icone/manifesto embutidos.
set -e
cd "$(dirname "$0")"
GO=${GO:-go}
if command -v rsrc >/dev/null 2>&1; then
  rsrc -manifest wolftune.manifest -ico wolftune.ico -arch amd64 -o rsrc_windows_amd64.syso
elif [ -x "$("$GO" env GOPATH)/bin/rsrc" ]; then
  "$("$GO" env GOPATH)/bin/rsrc" -manifest wolftune.manifest -ico wolftune.ico -arch amd64 -o rsrc_windows_amd64.syso
else
  echo "aviso: rsrc nao encontrado; seguindo sem regenerar o recurso (manifesto+icone)"
fi
"$GO" vet ./...
"$GO" test ./...
GOOS=windows GOARCH=amd64 "$GO" build -ldflags "-s -w -H windowsgui -X main.appMode=1" -o WolfTune.exe .
ls -la WolfTune.exe
