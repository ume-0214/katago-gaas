# ファイルの場所とアンインストール

## 設定と記録

既定では、次のフォルダに保存します。

```text
%LOCALAPPDATA%\katago-gaas
```

両方のサービスで共通のファイルです。

| ファイル名 | 内容 |
|---|---|
| `katago-gaas.ini` | サービスや GPU の選択、表示の言語などの設定 |
| `katago-gaas.log` | 処理の記録 |
| `katago-gaas.log.old` | 1 世代前の記録 |
| `last_create_error.log` | GPU を借りる要求が失敗したときなどの応答の記録 |
| `.start.lock` | GPU の起動処理の二重実行を防ぐファイル |
| `.session.lock` | 解析の二重実行を防ぐファイル |
| `.cancel` | 起動処理に中止を知らせるファイル |

サービスごとに分けているファイルです。

| 内容 | vast.ai | RunPod |
|---|---|---|
| Windows の機能で暗号化した API キー | `api_key.dat` | `api_key_runpod.dat` |
| 結果を確認できていない、GPU を借りる要求の記録 | `pending_create.txt` | `pending_create_runpod.txt` |
| 準備に失敗し、しばらく候補から外すマシンの記録 | `bad_machines.txt` | 作りません。 |
| SSH の公開鍵をアカウントに登録したことを示す記録 | `ssh_key_registered.txt` | 作りません。 |

RunPod では貸し出し元のマシンを選べないため、準備に失敗したマシンの記録を残しません。

`katago-gaas.log` には、そのときの表示の言語で処理の記録を書き込みます。
ログは、開くときに 1 MiB を超えていれば、1 世代分を残して新しいファイルに切り替えます。

初期設定で保存した API キーがない場合は、次のファイルも探します。

| vast.ai | RunPod |
|---|---|
| `%USERPROFILE%\.config\vastai\vast_api_key` | `%USERPROFILE%\.config\runpod\api_key` |

API キーを探す順序は[環境変数による設定](cli.ja.md#環境変数による設定)をご覧ください。

## SSH のファイル

既定では、次のフォルダに保存します。

```text
%USERPROFILE%\.ssh
```

両方のサービスで共通のファイルです。

| ファイル名 | 内容 |
|---|---|
| `vast_ed25519` | SSH の秘密鍵 |
| `vast_ed25519.pub` | SSH の公開鍵 |
| `katago_gaas.conf` | 借りたマシンへの接続設定。起動のたびに書き換えます。 |

SSH の接続先を確認するためのホスト鍵の記録は、サービスごとに分けます。

| vast.ai | RunPod |
|---|---|
| `known_hosts_katago_gaas` | `known_hosts_katago_gaas_runpod` |

| 設定 | vast.ai での記録 | RunPod での記録 | 新しく借りたとき |
|---|---|---|---|
| 予備を使わない | 接続先ごと | インスタンスの ID ごと | そのサービスの記録を作り直します。 |
| 予備を使う | インスタンスの ID ごと | インスタンスの ID ごと | もうないインスタンスの記録だけを取り除きます。 |

## LizzieYzy のフォルダ

| ファイル名 | 内容 |
|---|---|
| `config.txt` | LizzieYzy の設定。エンジン「KataGo (katago-gaas)」を登録します。 |
| `config.txt.katago-gaas.bak` | 登録前の設定の控え。元の設定ファイルがある場合に 1 度だけ作ります。 |

両方のサービスで同じエンジンを使います。

以前の名前「KataGo (vast.ai)」で登録済みの場合は、次に「起動」を押したときに名前だけが変わります。

## 外部への通信

既定の設定で、手元の PC の katago-gaas は次の通信を行います。

| 通信先 | vast.ai | RunPod |
|---|---|---|
| サービスの API（HTTPS） | `https://console.vast.ai/api` | `https://api.runpod.io` |
| 借りたインスタンス（SSH） | インスタンスに割り当てられた接続先 | インスタンスに割り当てられた接続先 |

API キーは、それぞれのサービスの API に送ります。利用状況の送信は行いません。

もう一方のサービスの API キーが設定されている場合は、ウィンドウで状態を確認するときと、コマンドの終わりに、そちらのインスタンス一覧も取得します。

借りたインスタンスの中では、次の通信を行います。

| 用途 | 通信先 |
|---|---|
| KataGo 本体の取得 | `github.com` |
| モデルの選択 | `katagotraining.org` |
| モデルの取得 | `media.katagotraining.org` |

ウォッチドッグは、自動停止と破棄のために、借りたサービスの API を使います。

| 項目 | vast.ai | RunPod |
|---|---|---|
| ウォッチドッグの通信先 | `https://console.vast.ai/api/v0/instances/` 以下 | `https://api.runpod.io/v2/pods/` 以下 |
| 使うキー | インスタンス側の `CONTAINER_API_KEY` | インスタンス側の `RUNPOD_API_KEY` |

手元の PC に保存したアカウントの API キーを、ウォッチドッグに渡す必要はありません。

## 使うのをやめるとき

**exe や設定ファイルを削除するだけでは、課金は止まりません。先にインスタンスを破棄してください。**

1. 解析を終えて、katago-gaas の「サービス:」で使ったサービスを選びます。
2. 「破棄」を押し、破棄の確認が終わるまで待ちます。
3. ウィンドウ左下の 3 つ目のボタン（外へ向かう矢印の付いた紫の四角）を押して「vast.ai の管理画面」または「RunPod の管理画面」を開き、KataGo 用のインスタンスが残っていないことを確認します。
4. 両方のサービスを使った場合は、もう一方でも同じ操作をします。
5. katago-gaas と LizzieYzy を閉じます。
6. LizzieYzy のエンジンの一覧から「KataGo (katago-gaas)」を削除します。以前の名前のままの場合は「KataGo (vast.ai)」を削除します。
7. `katago-gaas.exe` と `%LOCALAPPDATA%\katago-gaas` フォルダを削除します。
8. `%USERPROFILE%\.ssh` にある上記のファイルのうち、ほかで使っていないものを削除します。
9. サービスのアカウントに登録したキーのうち、ほかで使っていないものを削除します。

| 削除するキー | vast.ai | RunPod |
|---|---|---|
| API キー | [Keys ページ](https://cloud.vast.ai/manage-keys/)で削除します。 | [Settings](https://console.runpod.io/user/settings) の API Keys で削除します。 |
| SSH の公開鍵 | アカウントに登録した公開鍵を削除します。 | katago-gaas はアカウントに登録しないため、削除する必要はありません。 |

環境変数や別のファイルで API キーを指定した場合は、ほかで使っていなければ、その指定やファイルも削除してください。

LizzieYzy の設定を登録前の状態に戻したい場合は、LizzieYzy を閉じてから `config.txt.katago-gaas.bak` を使って復元できます。ただし、控えを作った後に変更したほかの設定も元に戻ります。
