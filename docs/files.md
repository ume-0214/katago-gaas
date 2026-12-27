# ファイルの場所とアンインストール

## 設定と記録

既定では、次のフォルダに保存します。

```text
%LOCALAPPDATA%\katago-gaas
```

| ファイル名 | 内容 |
|---|---|
| `katago-gaas.ini` | 設定 |
| `api_key.dat` | Windows の機能で暗号化した API キー |
| `katago-gaas.log` | 処理の記録 |
| `katago-gaas.log.old` | 1 世代前の記録 |
| `bad_machines.txt` | 準備に失敗し、しばらく候補から外すマシンの記録 |
| `pending_create.txt` | 結果を確認できていない、GPU を借りる要求の記録 |
| `last_create_error.log` | GPU を借りる要求が失敗したときなどの応答の記録 |
| `ssh_key_registered.txt` | SSH の公開鍵を登録したことを示す記録 |
| `.start.lock` | GPU の起動処理の二重実行を防ぐファイル |
| `.session.lock` | 解析の二重実行を防ぐファイル |
| `.cancel` | 起動処理に中止を知らせるファイル |

ログは、開くときに 1 MiB を超えていれば、1 世代分を残して新しいファイルに切り替えます。

## SSH のファイル

既定では、次のフォルダに保存します。

```text
%USERPROFILE%\.ssh
```

| ファイル名 | 内容 |
|---|---|
| `vast_ed25519` | SSH の秘密鍵 |
| `vast_ed25519.pub` | SSH の公開鍵 |
| `katago_gaas.conf` | 借りたマシンへの接続設定。起動のたびに書き換えます。 |
| `known_hosts_katago_gaas` | SSH の接続先を確認するための記録 |

## LizzieYzy のフォルダ

| ファイル名 | 内容 |
|---|---|
| `config.txt` | LizzieYzy の設定。エンジン「KataGo (vast.ai)」を登録します。 |
| `config.txt.katago-gaas.bak` | 登録前の設定の控え。元の設定ファイルがある場合に 1 度だけ作ります。 |

## 外部への通信

既定の設定で、手元の PC の katago-gaas が外部と通信するのは次の 2 つです。

- vast.ai の API との暗号化された通信（HTTPS）
- 借りたインスタンスへの SSH 接続

API キーは vast.ai の API にだけ送ります。利用状況の送信は行いません。

借りたインスタンスの中では、KataGo の配布物を GitHub から、モデルを katagotraining.org から取得します。ウォッチドッグも、自動停止のために vast.ai の API を使います。

## 使うのをやめるとき

**exe や設定ファイルを削除するだけでは、vast.ai の課金は止まりません。先にインスタンスを破棄してください。**

1. 解析を終えて、katago-gaas のウィンドウで「破棄」を押します。
2. 「vast.ai の管理画面」を開き、KataGo 用のインスタンスが残っていないことを確認します。
3. katago-gaas を閉じます。
4. LizzieYzy のエンジンの一覧から「KataGo (vast.ai)」を削除します。
5. `katago-gaas.exe` と `%LOCALAPPDATA%\katago-gaas` フォルダを削除します。
6. `%USERPROFILE%\.ssh` にある上記 4 ファイルのうち、ほかで使っていないものを削除します。
7. vast.ai のアカウントに登録した API キーと SSH の公開鍵も、ほかで使っていなければ削除します。

LizzieYzy の設定を登録前の状態に戻したい場合は、LizzieYzy を閉じてから `config.txt.katago-gaas.bak` を使って復元できます。ただし、控えを作った後に変更したほかの設定も元に戻ります。
