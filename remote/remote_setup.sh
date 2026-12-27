#!/bin/bash
# vast.ai インスタンス上で実行する KataGo セットアップ。
# 何度実行しても同じ結果になる(ダウンロード済みならスキップ)。
set -euo pipefail

KATAGO_VERSION="${KATAGO_VERSION:-v1.19.0}"
KATAGO_BUILD="${KATAGO_BUILD:-cuda12.8-cudnn9.8.0}"
DIR=/root/katago
mkdir -p "$DIR"
cd "$DIR"

# 同時に 2 つは動かさない(RunPod では、Pod の起動時にもこの準備が動く)。先に動いているほうが終わるのを待つ。
if command -v flock >/dev/null 2>&1; then
  exec 9>"$DIR/.setup.lock"
  flock -n 9 || { echo "[setup] waiting for the setup that is already running"; flock 9; }
fi

# 通信が固まっても待ち続けないよう、ダウンロードには時間制限を付ける。
fetch() { curl -fsSL --retry 3 --connect-timeout 20 --max-time 600 "$@"; }

# --- KataGo 本体 ---
if [ ! -x "$DIR/katago" ]; then
  zip="katago-${KATAGO_VERSION}-${KATAGO_BUILD}-linux-x64.zip"
  echo "[setup] downloading $zip"
  fetch -o "$zip" "https://github.com/lightvector/KataGo/releases/download/${KATAGO_VERSION}/${zip}"
  python3 -m zipfile -e "$zip" "$DIR"
  rm -f "$zip"
  chmod +x "$DIR/katago"
fi

# 配布バイナリは AppImage。コンテナには FUSE が無いので一度だけ展開して使う。
if [ ! -x "$DIR/squashfs-root/AppRun" ]; then
  echo "[setup] extracting AppImage"
  (cd "$DIR" && ./katago --appimage-extract >/dev/null)
fi

# --- ネットワーク(最強の確定レート済みネットワーク) ---
if [ ! -s "$DIR/model.bin.gz" ]; then
  url="${KATAGO_MODEL_URL:-}"
  if [ -z "$url" ]; then
    url=$(fetch https://katagotraining.org/networks/ \
      | grep -i 'Strongest confidently-rated network' \
      | grep -oE 'https://media\.katagotraining\.org/[^"]+\.bin\.gz' | head -1)
  fi
  [ -n "$url" ] || { echo "[setup] ERROR: network URL not found" >&2; exit 1; }
  echo "[setup] downloading network: $url"
  fetch -o model.bin.gz.part "$url"
  mv model.bin.gz.part model.bin.gz
  basename "$url" > model_name.txt
fi

# --- GTP 起動ラッパー(非対話 SSH でも CUDA ライブラリを見つけられるように) ---
cat > "$DIR/gtp.sh" <<'GTP_EOF'
#!/bin/bash
export LD_LIBRARY_PATH="/usr/local/cuda/lib64:/usr/local/nvidia/lib64:${LD_LIBRARY_PATH:-}"
cd /root/katago
# RTX 3090 のベンチマーク推奨値。GPU を変えたら katago benchmark で再調整する。
exec ./squashfs-root/AppRun gtp -model model.bin.gz -config gtp.cfg \
  -override-config "numSearchThreads=${KATAGO_THREADS:-16},nnMaxBatchSize=${KATAGO_BATCH:-8},numNNServerThreadsPerModel=2,logToStderr=false" "$@"
GTP_EOF
chmod +x "$DIR/gtp.sh"

# --- 設定ファイル ---
if [ ! -f "$DIR/gtp.cfg" ]; then
  cp "$DIR/default_gtp.cfg" "$DIR/gtp.cfg"
fi

echo "[setup] done: $(cat model_name.txt 2>/dev/null)"
