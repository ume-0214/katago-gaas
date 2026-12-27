#!/bin/bash
# インスタンスが起動するたびに vast.ai が実行する(onstart)。止め忘れ防止のウォッチドッグを立ち上げる。
# 起動する側が、下の IDLE_LIMIT_MIN と MAX_HOURS の値を整数に置き換えてから渡す。
# 手元の PC が落ちても、このインスタンスは自分で自分を停止する(停止を再開するとウォッチドッグも新しく動く)。
cat > /root/watchdog.sh <<'WATCHDOG_EOF'
#!/bin/bash
IDLE_LIMIT_MIN=@IDLE_LIMIT_MIN@
MAX_HOURS=@MAX_HOURS@
LOG=/root/watchdog.log
envval() { tr '\0' '\n' < /proc/1/environ | sed -n "s/^$1=//p" | head -1; }
ID=$(envval CONTAINER_ID)
KEY=$(envval CONTAINER_API_KEY)
API="https://console.vast.ai/api/v0/instances/${ID}/"
log() { echo "$(date -u +%FT%TZ) $*" >> "$LOG"; }
# API を呼び、HTTP 200 かつ本文が success: true のときだけ成功(0)を返す。
api() {
  local out code
  out=$(curl -s -w '\n%{http_code}' --connect-timeout 15 --max-time 45 \
    -H "Authorization: Bearer $KEY" "$@" "$API") || { log "  curl failed"; return 1; }
  code=${out##*$'\n'}
  log "  HTTP $code ${out%$'\n'*}"
  [ "$code" = 200 ] && grep -q '"success": *true' <<<"$out"
}

shutdown_self() {
  log "shutting down: $1"
  local tries=0
  while true; do
    tries=$((tries + 1))
    if api -X PUT -H 'Content-Type: application/json' -d '{"state":"stopped"}'; then
      log "stop accepted (#$tries)"
    else
      log "stop failed (#$tries)"
    fi
    # 停止できていればこのウォッチドッグも止まっている。10 回(約5分)試してもまだ動いているなら、
    # 課金を止めるために破棄も試す(ディスクは消える)。
    if [ "$tries" -ge 10 ]; then
      log "still running; trying destroy"
      api -X DELETE
    fi
    sleep 30
  done
}

if [ -z "$ID" ] || [ -z "$KEY" ]; then
  log "no CONTAINER_ID/CONTAINER_API_KEY; watchdog disabled"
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
