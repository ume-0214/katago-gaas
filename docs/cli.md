# コマンドライン

初期設定を済ませた後は、コマンドプロンプトからも使えます。

| コマンド | 動作 |
|---|---|
| `katago-gaas.exe` | 操作用のウィンドウを開きます。 |
| `katago-gaas.exe session` | GPU を用意して LizzieYzy を起動します。LizzieYzy を閉じると GPU を停止します。 |
| `katago-gaas.exe start` | GPU と KataGo を使える状態にします。LizzieYzy は起動しません。 |
| `katago-gaas.exe stop` | GPU を停止し、停止したことを確認します。ディスクは残します。停止を確認できない場合は、課金が続くのを防ぐために破棄を試みます。 |
| `katago-gaas.exe destroy` | KataGo 用のインスタンスをディスクごと破棄し、残っていないことを確認します。 |
| `katago-gaas.exe status` | インスタンスの状態と残高を表示します。 |
| `katago-gaas.exe version` | バージョンを表示します。 |

状態を確認する例です。

```bat
katago-gaas.exe status
```

**`start` は準備ができると GPU を動かしたまま終了します。** 使い終わったら `stop` または `destroy` を実行してください。

`session` と `start` の実行中に Ctrl+C を押すと、中断して後始末をします。後始末が終わるまで待ってください。

## いまあるインスタンスの GPU が指定と違うとき

`start` と `session` では、[GPU を切り替える](usage.md#gpu-を切り替える)かどうかを確認できません。GPU の種類が違う場合は、何も変更せずに終了コード 4 で終わります。

| インスタンスの状態 | 終了後の状態 |
|---|---|
| 停止中 | そのまま残ります。 |
| 動作中 | **動いたままで、GPU の課金が続きます。** 使わないときは `katago-gaas.exe stop` を実行してください。 |

- GPU を切り替えるには、先に `katago-gaas.exe destroy` を実行してから、もう一度 `start` または `session` を実行します。
- いまの GPU を使うには、GPU の指定を元に戻してから、もう一度実行します。

## 環境変数による設定

`katago-gaas.ini` の各項目は、同じ名前の環境変数でも指定できます。

次の環境変数も使えます。

| 環境変数 | 用途 |
|---|---|
| `KATAGO_GAAS_HOME` | SSH のファイルなどの配置の基準になるホームフォルダを指定します。 |
| `KATAGO_GAAS_STATE_DIR` | 設定、ログ、ロックファイルなどを置くフォルダを指定します。 |
| `VAST_API_KEY` | API キーを直接指定します。 |
| `VAST_API_KEY_FILE` | API キーを記載したファイルを指定します。 |

API キーは次の順に探します。

1. 環境変数 `VAST_API_KEY`
2. 環境変数 `VAST_API_KEY_FILE` が指すファイル
3. 初期設定で保存した `api_key.dat`
4. `%USERPROFILE%\.config\vastai\vast_api_key`

保存済みの `api_key.dat` があるのに復号できない場合は、別の場所のキーで代用しません。
