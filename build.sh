#!/bin/bash
# Windows 用の katago-gaas.exe を作る(Linux / WSL / macOS 上の Go で動く)。
#   ./build.sh            テストを通してから dist/katago-gaas.exe を作る
#   ./build.sh --res      先にアイコンと manifest の埋め込みファイル(rsrc_windows_amd64.syso)を作り直す
set -euo pipefail
cd "$(dirname "$0")"

if [ "${1:-}" = "--res" ]; then
  python3 res/make_icon.py res/katago-gaas.ico
  # rsrc は、アイコンと manifest を Go のリンカが取り込める形にまとめる道具(ビルド時にだけ使う)。
  (cd "$(mktemp -d)" && go run github.com/akavel/rsrc@v0.10.2 -arch amd64 \
    -manifest "$OLDPWD/res/katago-gaas.manifest" -ico "$OLDPWD/res/katago-gaas.ico" \
    -o "$OLDPWD/rsrc_windows_amd64.syso")
fi

go vet .
GOOS=windows GOARCH=amd64 go vet ./...
go test . -count=1

mkdir -p dist
# -H windowsgui: ダブルクリックしたときに黒い窓を開かない
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H windowsgui" -o dist/katago-gaas.exe .
echo "built: dist/katago-gaas.exe"
