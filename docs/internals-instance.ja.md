# KataGo の準備とウォッチドッグ

借りたインスタンスの中で行う KataGo の準備と、使っていないインスタンスを自動で停止するウォッチドッグの仕組みです。

## KataGo の準備

両方のサービスで同じ準備スクリプト `remote/remote_setup.sh` を使います。`flock` が使える場合は、同じスクリプトが二重に動かないようにします。

新しく借りたときは、vast.ai でも RunPod でも、インスタンスが起動時に SSH 接続を待たずに KataGo とモデルのダウンロードを始め、続けて試運転をします。

| 項目 | 内容 |
|---|---|
| KataGo | v1.19.0 |
| 配布ビルド | `cuda12.8-cudnn9.8.0`、Linux x64 |
| 配布形式 | AppImage 形式。コンテナ内では展開して実行します。 |
| モデルの取得元 | [katagotraining.org の Networks ページ](https://katagotraining.org/networks/) |
| モデルの選び方 | 新しく借りるたびに、その時点での `Strongest confidently-rated network` を取得します。 |
| 確認時点でのモデル | `kata1-tf3-b11c768-s12502M-d6619M`（11 ブロック・768 チャンネル） |
| `numSearchThreads` | `16` |
| `nnMaxBatchSize` | `8` |
| `numNNServerThreadsPerModel` | `2` |

KataGo の設定は GPU の種類にかかわらず同じです。GPU ごとの速さの比較については、[参考: 実測の記録](billing.ja.md#参考-実測の記録)をご覧ください。

## インスタンス側の主なファイル

どちらのサービスでも、KataGo は `/root/katago` から使います。

| 項目 | vast.ai | RunPod |
|---|---|---|
| KataGo とモデルの保存先 | `/root/katago` | `/workspace/katago` |
| `/root/katago` | ディレクトリ | `/workspace/katago` へのシンボリックリンク |
| 停止時の扱い | ディスクが残ります。 | `/workspace` が残り、コンテナのディスクは消えます。 |

KataGo の準備と実行に使う主なファイルです。

| パス | 内容 |
|---|---|
| `/root/katago/katago` | ダウンロードした KataGo 本体 |
| `/root/katago/squashfs-root/` | AppImage を展開したディレクトリ |
| `/root/katago/model.bin.gz` | 学習済みモデル |
| `/root/katago/model_name.txt` | 取得したモデルのファイル名 |
| `/root/katago/gtp.cfg` | KataGo の GTP 用設定 |
| `/root/katago/gtp.sh` | CUDA のライブラリの場所などを設定して KataGo を起動するスクリプト |
| `/root/katago/.katago-gaas-verified` | 準備と動作確認が済んだことを示す印 |
| `/root/watchdog.sh` | 自動停止のウォッチドッグ |
| `/root/watchdog.log` | ウォッチドッグの動作記録 |

RunPod では、SSH のホスト鍵も `/workspace` に保存します。

| パス | 内容 |
|---|---|
| `/workspace/.katago-gaas/hostkeys/` | 停止しても残る SSH のホスト鍵 |
| `/etc/ssh/` | 起動時にホスト鍵を戻す場所 |

初回はそのインスタンス用にホスト鍵を作り、`/workspace/.katago-gaas/hostkeys/` に保存します。再開時は保存した鍵を `/etc/ssh/` に戻します。

## 再開時の準備を短縮する仕組み

### 新しく借りたときの処理

手元の PC は、SSH の接続先を `katago_gaas.conf` に書き込みます。

どちらのサービスでも、インスタンスが準備と試運転に成功すると、`.katago-gaas-verified` に印を付けます。PC は通常 1 回の SSH 接続で準備が終わるのを待ち、印とウォッチドッグを[再開時と同じ方法](#再開時の確認)で確かめます。

vast.ai では、SSH で接続できるようになってから起動スクリプトが動くことがあります。準備がまだ始まっていない間も含め、PC は 1 回の接続で最大 20 秒待ちます。準備が続いていれば、接続し直して待ちます。

起動時の準備や試運転に失敗した場合や、準備が始まらなかった場合は、PC から SSH で接続して次の処理を行います。

1. `remote_setup.sh` で KataGo とモデルを準備します。
2. `gtp.sh` に `name` と `quit` を送り、KataGo の応答と正常終了を確認します。
3. ウォッチドッグが動いていることと、起動時の設定値が記録されていることを確認します。
4. `.katago-gaas-verified` に印を付けます。

どちらの場合も、印は準備スクリプトの SHA-256 ハッシュの先頭 8 バイトを 16 進数で書いたものです。

### RunPod の接続先の確認

RunPod では再開のたびに SSH の接続先の IP アドレスや公開ポートが変わります。

インスタンスの一覧には SSH の接続先が含まれないため、`GET /v2/pods/{id}` で `ssh.direct.host` と `ssh.direct.port` を取得します。

再開直後の 2〜3 秒は、前回の接続先と稼働時間が返ることがあります。次の手順で接続先を確認します。

1. 個別取得の応答から `startedAt` と `runtime.uptime` を読みます。
2. 応答の `Date` ヘッダーの時刻から `startedAt` を引き、今回の起動からの経過秒数を求めます。
3. `runtime.uptime` が経過秒数より 5 秒を超えて長ければ、前回の接続先と判断し、取得し直します。
4. SSH で接続できなかった場合も、インスタンスを個別に取得し直します。
5. 接続先が変わっていれば、`katago_gaas.conf` を書き直して接続を試します。

### 手元の PC での SSH のホスト鍵の記録

SSH のホスト鍵の記録はサービスごとに分けています。

| 項目 | vast.ai | RunPod |
|---|---|---|
| `UserKnownHostsFile` のファイル名 | `known_hosts_katago_gaas` | `known_hosts_katago_gaas_runpod` |
| `HostKeyAlias`（予備を使わない場合） | 指定しません。接続先ごとに記録します。 | `katago-gaas-<ID>` |
| `HostKeyAlias`（予備を使う場合） | `katago-gaas-<ID>` | `katago-gaas-<ID>` |

予備を使う場合は、どちらのサービスでもインスタンスの ID ごとにホスト鍵を記録します。新しく借りたときは、もうないインスタンスの記録だけを取り除きます。

予備を使わない場合は、新しく借りると、そのサービスのホスト鍵の記録を作り直します。

RunPod では、再開のたびに接続先が変わっても、同じインスタンスのホスト鍵と照合できます。

### 再開時の確認

再開時は、次の条件を SSH 接続で確認します。

- 準備済みの印が現在の準備スクリプトと一致する。
- `gtp.sh` が実行できる。
- `model.bin.gz` が存在し、空ではない。
- ウォッチドッグが動いている。

| 確認結果 | 処理 |
|---|---|
| 条件を満たす | 準備スクリプトの実行と KataGo の試運転を省きます。 |
| 印がない、準備スクリプトが変わった、または必要なファイルがない | 準備と試運転をやり直します。 |
| 準備済みだがウォッチドッグの動作を確認できない | 数回確認し直し、動作を確認できなければ準備を中止します。 |

RunPod では、準備済みの印が一致せずに準備と試運転をやり直したときは、約 30 秒掛かりました。次の再開は約 10 秒でした。

### LizzieYzy に登録するエンジンコマンド

両方のサービスで、エンジン名は「KataGo (katago-gaas)」です。

既定の配置では、次の形になります。

```text
C:\Windows\System32\OpenSSH\ssh.exe -F <ユーザーフォルダ>\.ssh\katago_gaas.conf katago-gaas /root/katago/gtp.sh
```

実際にはユーザーフォルダのフルパスを使い、空白を含むパスは引用符で囲みます。

サービスを切り替えた後も同じコマンドを使います。起動処理で `katago_gaas.conf` の接続先を書き換えます。

以前の名前「KataGo (vast.ai)」で katago-gaas のエンジンが登録されている場合は、次の解析セッションの開始時に名前だけを直します。コマンド、既定のエンジンの指定、ほかのエンジンの登録は変えません。

## ウォッチドッグの動作

### 起動時の設定

| 項目 | vast.ai | RunPod |
|---|---|---|
| 起動スクリプト | `remote/remote_onstart.sh` | `remote/remote_boot_runpod.sh` |
| 実行方法 | インスタンスの起動時に vast.ai が `onstart` を実行します。 | コンテナの最初のコマンドとして実行します。 |

新しく借りるときに、スクリプトの `IDLE_LIMIT_MIN` と `MAX_HOURS` を設定値に置き換えます。どちらのサービスでも、起動スクリプトの後ろに `remote/remote_boot_prep.sh` を付けます。準備済みの印がなければ、この部分で KataGo の準備と試運転をバックグラウンドで始めます。

vast.ai の `onstart` の上限は 4048 文字です。注釈の行を除き、gzip で圧縮して base64 に変換したものを渡します。それでも上限を超える場合は、準備を先に始める部分を省き、ウォッチドッグだけを渡します。RunPod には起動スクリプトをそのまま渡します。

インスタンスを再開すると、新しく借りたときの値で、新しいウォッチドッグが起動します。

RunPod の起動スクリプトは、起動のたびに次の処理も行います。

1. `/workspace/katago` を `/root/katago` から使えるようにします。
2. SSH のホスト鍵を作るか、保存してある鍵を戻します。
3. ウォッチドッグを起動します。
4. 準備と動作確認が済んだ印がなければ、KataGo の準備と試運転をバックグラウンドで始めます。
5. イメージ本来の `/start.sh` に処理を引き継ぎます。

### 自動停止の判定

ウォッチドッグは 60 秒ごとに次の処理を行います。

1. 起動から `MAX_HOURS` 時間が経過していれば、自動停止の処理に入ります。
2. `nvidia-smi` で GPU 使用率を取得します。
3. 使用率が 5% 以上なら、未使用時間のカウントを 0 に戻します。
4. 使用率が 5% 未満なら、カウントを 1 増やします。
5. カウントが `IDLE_LIMIT_MIN` に達したら、自動停止の処理に入ります。

GPU 使用率を取得できなかった場合は 0% として扱います。

### 自動停止の処理

自動停止には、インスタンス側で用意されている ID と API キーを使います。

| 項目 | vast.ai | RunPod |
|---|---|---|
| インスタンスの ID | `CONTAINER_ID` | `RUNPOD_POD_ID` |
| インスタンス用のキー | `CONTAINER_API_KEY` | `RUNPOD_API_KEY` |
| 停止の要求 | `PUT /v0/instances/{id}/` | `POST /v2/pods/{id}/action` |
| 停止の要求の本文 | `{"state":"stopped"}` | `{"action":"stop"}` |
| 停止要求の成功判定 | HTTP 200 で `success` が `true` | HTTP 200 |
| 破棄の要求 | `DELETE /v0/instances/{id}/` | `DELETE /v2/pods/{id}` |
| 破棄要求の成功判定 | HTTP 200 で `success` が `true` | HTTP 204 |

RunPod のインスタンス内の `RUNPOD_API_KEY` は、そのインスタンス用のキーです。手元の PC で同じ名前の環境変数に指定できるアカウントの API キーとは別のものです。

手元の PC に保存した API キーをインスタンスに渡す必要はありません。

停止の要求を送った後もウォッチドッグが動いていれば、30 秒間隔で処理を繰り返します。10 回目以降は破棄も試みます。
