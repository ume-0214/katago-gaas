# コマンドライン

初期設定を済ませた後は、コマンドプロンプトからも使えます。

| コマンド | 動作 |
|---|---|
| `katago-gaas.exe` | 操作用のウィンドウを開きます。 |
| `katago-gaas.exe session` | GPU を用意して LizzieYzy を起動します。LizzieYzy を閉じると GPU を停止します。 |
| `katago-gaas.exe start` | GPU と KataGo を使える状態にします。LizzieYzy は起動しません。 |
| `katago-gaas.exe stop` | GPU を停止し、停止したことを確認します。KataGo とモデルは残します。停止を確認できない場合は、課金が続くのを防ぐために破棄を試みます。 |
| `katago-gaas.exe destroy` | KataGo 用のインスタンスをディスクごと破棄し、残っていないことを確認します。 |
| `katago-gaas.exe status` | インスタンスの状態と残高を表示します。 |
| `katago-gaas.exe version` | バージョンを表示します。 |

状態を確認する例です。

```bat
katago-gaas.exe status
```

**`start` は準備ができると GPU を動かしたまま終了します。** 使い終わったら `stop` または `destroy` を実行してください。

`session` と `start` の実行中に Ctrl+C を押すと、中断して後始末をします。後始末が終わるまで待ってください。

## サービスの指定

ウィンドウで選んだサービスは `katago-gaas.ini` の `SERVICE` に保存されます。コマンドラインでもその設定を使います。既定は `vastai` です。

| 項目 | vast.ai | RunPod |
|---|---|---|
| 設定ファイル | `SERVICE=vastai` | `SERVICE=runpod` |
| コマンドプロンプトでの指定 | `set SERVICE=vastai` | `set SERVICE=runpod` |

RunPod で RTX 4090 を使う例です。

```bat
set SERVICE=runpod
set GPU=RTX 4090
katago-gaas.exe status
katago-gaas.exe session
```

このコマンドプロンプトで指定した値を取り消すには、次のように実行します。

```bat
set SERVICE=
set GPU=
```

`stop` と `destroy` の対象は、選んだサービスにある KataGo 用のインスタンスです。サービスを切り替えても、切り替える前のインスタンスは停止も破棄もされません。

どのコマンドも、終わりに、もう一方のサービスに KataGo 用のインスタンスが残っていないかを調べ、残っていれば注意を表示します。API キーを設定していないサービスは調べません。API キーを設定しているのに調べられなかった場合は、確認できなかったことを表示します。

両方のサービスを使った場合に、それぞれの状態を確認する例です。

```bat
set SERVICE=vastai
katago-gaas.exe status
set SERVICE=runpod
katago-gaas.exe status
set SERVICE=
```

## いまあるインスタンスの GPU が指定と違うとき

`start` と `session` では、[GPU を切り替える](usage.md#gpu-を切り替える)かどうかを確認できません。GPU の種類が違う場合は、何も変更せずに終了コード 4 で終わります。

| インスタンスの状態 | 終了後の状態 |
|---|---|
| 停止中 | そのまま残ります。 |
| 動作中 | **動いたままで、GPU の課金が続きます。** 使わないときは `katago-gaas.exe stop` を実行してください。 |

- GPU を切り替えるには、先に `katago-gaas.exe destroy` を実行してから、もう一度 `start` または `session` を実行します。
- いまの GPU を使うには、GPU の指定を元に戻してから、もう一度実行します。

## 環境変数による設定

`katago-gaas.ini` の各項目は、同じ名前の環境変数でも指定できます。環境変数の値が設定ファイルより優先されます。

| 環境変数 | 用途 |
|---|---|
| `SERVICE` | `vastai` または `runpod` を指定します。 |
| `GPU` | `RTX 3090` / `RTX 4090` / `RTX 5090` のどれかを指定します。 |
| `KATAGO_GAAS_HOME` | SSH のファイルなどの配置の基準になるホームフォルダを指定します。 |
| `KATAGO_GAAS_STATE_DIR` | 設定、ログ、ロックファイルなどを置くフォルダを指定します。 |

サービスごとの環境変数は次のとおりです。

| 用途 | vast.ai | RunPod |
|---|---|---|
| API キーを直接指定 | `VAST_API_KEY` | `RUNPOD_API_KEY` |
| API キーを記載したファイルを指定 | `VAST_API_KEY_FILE` | `RUNPOD_API_KEY_FILE` |
| API の接続先を指定 | `VAST_API_BASE` | `RUNPOD_API_BASE` |
| API の接続先の既定値 | `https://console.vast.ai/api` | `https://api.runpod.io` |

API キーは、サービスごとに次の順で探します。

| 優先順 | vast.ai | RunPod |
|---|---|---|
| 1 | 環境変数 `VAST_API_KEY` | 環境変数 `RUNPOD_API_KEY` |
| 2 | `VAST_API_KEY_FILE` が指すファイル | `RUNPOD_API_KEY_FILE` が指すファイル |
| 3 | 初期設定で保存した `api_key.dat` | 初期設定で保存した `api_key_runpod.dat` |
| 4 | `%USERPROFILE%\.config\vastai\vast_api_key` | `%USERPROFILE%\.config\runpod\api_key` |

初期設定で保存したキーがあるのに復号できない場合は、別の場所のキーで代用しません。

環境変数でキーやキーのファイルを指定している場合は、ウィンドウで API キーを入れ直しても環境変数の指定が優先されます。

サービスごとの既定値、料金の単位、そのほかの項目は[設定](settings.md)をご覧ください。
