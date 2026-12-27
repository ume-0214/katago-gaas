#!/bin/bash
# RunPod の Pod が起動するたびに、コンテナの最初のコマンドとして実行する(このあと /start.sh が sshd を起動する)。
# RunPod は停止のたびにコンテナのディスクを消し、/workspace だけを残す。そこで起動のたびに次のことを行う。
#   1. KataGo の置き場所(/workspace/katago)を /root/katago から使えるようにする
#   2. SSH のホスト鍵を /workspace から戻す(再開のたびにホスト鍵が変わらないように)
#   3. 止め忘れ防止のウォッチドッグを立ち上げる
# 起動する側が、下の IDLE_LIMIT_MIN と MAX_HOURS の値を整数に置き換えてから渡す。
KEEP=/workspace/.katago-gaas
mkdir -p /workspace/katago "$KEEP/hostkeys"
if [ ! -L /root/katago ]; then
  rm -rf /root/katago
  ln -s /workspace/katago /root/katago
fi

mkdir -p /etc/ssh
if ls "$KEEP"/hostkeys/ssh_host_*_key >/dev/null 2>&1; then
  cp -p "$KEEP"/hostkeys/ssh_host_* /etc/ssh/
else
  # 初回: イメージに入っている鍵は使わず、この Pod 用に作る。
  rm -f /etc/ssh/ssh_host_*
  ssh-keygen -A >/dev/null 2>&1
  cp -p /etc/ssh/ssh_host_* "$KEEP/hostkeys/"
fi
chmod 600 /etc/ssh/ssh_host_*_key 2>/dev/null

cat > /root/watchdog.sh <<'WATCHDOG_EOF'
#!/bin/bash
IDLE_LIMIT_MIN=@IDLE_LIMIT_MIN@
MAX_HOURS=@MAX_HOURS@
LOG=/root/watchdog.log
envval() { tr '\0' '\n' < /proc/1/environ | sed -n "s/^$1=//p" | head -1; }
ID=$(envval RUNPOD_POD_ID)
KEY=$(envval RUNPOD_API_KEY)
API="https://api.runpod.io/v2/pods/${ID}"
log() { echo "$(date -u +%FT%TZ) $*" >> "$LOG"; }
# API を呼び、HTTP の状態コードが want のときだけ成功(0)を返す。本文は記録しない(公開鍵などを含むため)。
api() {
  local want=$1 url=$2 code
  shift 2
  code=$(curl -s -o /dev/null -w '%{http_code}' --connect-timeout 15 --max-time 45 \
    -H "Authorization: Bearer $KEY" "$@" "$url") || { log "  curl failed"; return 1; }
  log "  HTTP $code"
  [ "$code" = "$want" ]
}

shutdown_self() {
  log "shutting down: $1"
  local tries=0
  while true; do
    tries=$((tries + 1))
    if api 200 "$API/action" -X POST -H 'Content-Type: application/json' -d '{"action":"stop"}'; then
      log "stop accepted (#$tries)"
    else
      log "stop failed (#$tries)"
    fi
    # 停止できていればこのウォッチドッグも止まっている。10 回(約5分)試してもまだ動いているなら、
    # 課金を止めるために破棄も試す(ディスクは消える)。
    if [ "$tries" -ge 10 ]; then
      log "still running; trying terminate"
      api 204 "$API" -X DELETE
    fi
    sleep 30
  done
}

if [ -z "$ID" ] || [ -z "$KEY" ]; then
  log "no RUNPOD_POD_ID/RUNPOD_API_KEY; watchdog disabled"
  exit 1
fi
log "started: idle limit ${IDLE_LIMIT_MIN}min, max ${MAX_HOURS}h"
start=$(date +%s)
idle=0
while true; do
  sleep 60
  if [ $(( $(date +%s) - start )) -ge $((MAX_HOURS * 3600)) ]; then
    shutdown_self "max ${MAX_HOURS}h reached"
  fi
  util=$(timeout 15 nvidia-smi --query-gpu=utilization.gpu --format=csv,noheader,nounits 2>/dev/null | sort -n | tail -1)
  case "$util" in ''|*[!0-9]*) util=0 ;; esac
  if [ "$util" -ge 5 ]; then idle=0; else idle=$((idle + 1)); fi
  if [ "$idle" -ge "$IDLE_LIMIT_MIN" ]; then shutdown_self "GPU idle for ${idle}min"; fi
done
WATCHDOG_EOF
chmod +x /root/watchdog.sh
pkill -f '^/bin/bash /root/watchdog\.sh' 2>/dev/null   # 念のため、前回のウォッチドッグが残っていれば止める
nohup setsid /root/watchdog.sh >/dev/null 2>&1 < /dev/null &

# KataGo の準備と試運転を、SSH でつながる前から始めておく(新しく借りたときの待ち時間を短くする)。
#   - 動かすのは、まだ「準備と動作確認が済んだ印」が無いときだけ(新しく借りた直後)。
#   - 動いている間は PREP のファイルを置く(コンテナのディスクの上なので、停止すれば消える)。
#     起動する側は、このファイルが消えるのを待ってから印を確かめる。
#   - 印は、準備と試運転の両方が成功したときだけ付ける。失敗したら、起動する側が SSH でつないでから準備をやり直す。
# 起動する側が、下の SETUP_SCRIPT(準備スクリプトの全文)と SETUP_STAMP(その指紋)を置き換えてから渡す。
PREP=/root/.katago-gaas-prep-running
MARK=/root/katago/.katago-gaas-verified
rm -f "$PREP"
if [ ! -e "$MARK" ]; then
  cat > /root/katago-gaas-setup.sh <<'KATAGO_GAAS_SETUP_EOF'
@SETUP_SCRIPT@
KATAGO_GAAS_SETUP_EOF
  cat > /root/katago-gaas-prep.sh <<'KATAGO_GAAS_PREP_EOF'
#!/bin/bash
trap 'rm -f /root/.katago-gaas-prep-running' EXIT
at() { echo "$(date -u +%T) $*"; }   # 記録に時刻を付ける(時間が掛かったときに、どこで掛かったかを調べるため)
at "prep started"
bash /root/katago-gaas-setup.sh || { at "setup failed"; exit 1; }
at "setup done"
# 試運転: 名前を答えて、正常に終了すること
out=$(printf 'name\nquit\n' | /root/katago/gtp.sh 2>/dev/null) || { at "trial run failed"; exit 1; }
printf '%s\n' "$out" | grep -q '^= KataGo' || { at "trial run gave no answer"; exit 1; }
echo @SETUP_STAMP@ > /root/katago/.katago-gaas-verified
at "verified"
KATAGO_GAAS_PREP_EOF
  chmod +x /root/katago-gaas-prep.sh
  touch "$PREP"
  nohup setsid /root/katago-gaas-prep.sh > /root/katago-gaas-prep.log 2>&1 < /dev/null &
fi
