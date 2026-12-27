# インスタンスが起動するたびに実行するスクリプト(vast.ai の onstart、RunPod の最初のコマンド)の後ろに付け足す部分。
# KataGo の準備と試運転を、SSH でつながる前から始めておく(新しく借りたときの待ち時間を短くする)。
#   - 動かすのは、まだ「準備と動作確認が済んだ印」が無いときだけ(新しく借りた直後)。
#   - 動いている間は PREP のファイルを置く。起動する側は、このファイルが消えるのを待ってから印を確かめる。
#     前回の起動のときのものが残っていても、ここで消す(動いていたものは、停止したときに止まっている)。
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
