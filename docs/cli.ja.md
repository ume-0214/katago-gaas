# コマンドライン

初期設定を済ませた後は、コマンドプロンプトからも使えます。

| コマンド | 動作 |
|---|---|
| `katago-gaas.exe` | 操作用のウィンドウを開きます。 |
| `katago-gaas.exe session` | GPU を用意して LizzieYzy を起動します。LizzieYzy を閉じると GPU を停止します。 |
| `katago-gaas.exe start` | GPU と KataGo を使える状態にします。LizzieYzy は起動しません。 |
| `katago-gaas.exe stop` | GPU を停止し、停止したことを確認します。KataGo とモデルは残します。停止を確認できない場合は、課金が続くのを防ぐために破棄を試みます。 |
| `katago-gaas.exe destroy [ID ...]` | 指定した ID のインスタンスだけをディスクごと破棄し、破棄を確認します。ID を付けなければ、KataGo 用のインスタンスをすべて破棄します。 |
| `katago-gaas.exe status` | インスタンスの ID、状態、残高を表示します。KataGo 用が複数ある場合は、GPU の種類も表示します。 |
| `katago-gaas.exe version` | バージョンを表示します。 |

コマンド名は大文字と小文字を区別しません。`katago-gaas.exe Stop` でも `katago-gaas.exe stop` と同じです。

コマンドのメッセージも、ウィンドウと同じ[表示の言語](settings.ja.md#表示の言語)の設定に従います。

状態を確認する例です。

```bat
katago-gaas.exe status
```

**`start` は準備ができると GPU を動かしたまま終了します。** 使い終わったら `stop` または `destroy` を実行してください。

`session` と `start` の実行中に Ctrl+C を押すと、中断して後始末をします。後始末が終わるまで待ってください。

vast.ai に再開を要求した後は、Ctrl+C を押しても応答を最大 30 秒待ちます。再開を断られたことを見逃さないためです。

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

## GPU を切り替える

コマンドラインで、借りる GPU の種類を切り替える方法です。いまの RTX 3090 から RTX 4090 に切り替える例で説明します。ウィンドウで操作する場合は、[GPU を切り替える](usage.ja.md#gpu-を切り替える)をご覧ください。

借りる GPU の種類は、設定ファイルまたは環境変数の `GPU` に `RTX 3090` / `RTX 4090` / `RTX 5090` のどれかを指定します。

### 予備を使わない場合（既定）

KataGo 用の RTX 3090 のインスタンスが残っている状態で、RTX 4090 を指定して起動します。

```bat
set GPU=RTX 4090
katago-gaas.exe session
```

いまあるインスタンスの GPU と指定した GPU の種類が違うと、ウィンドウでは切り替えるかどうかの確認画面が出ます。`start` と `session` では確認できないため、何も変更せずに終了コード 4 で終わります。

表示例です（抜粋）。

```text
[katago-gaas] いまあるインスタンス abcd1234efgh56 の GPU は RTX 3090 です(選んでいる GPU: RTX 4090)
[katago-gaas] 何も変更していません。GPU を切り替えるには、「破棄」を実行してから、もう一度起動してください。いまの GPU を使うには、GPU の選択を RTX 3090 に戻してください
```

| インスタンスの状態 | 終了後の状態 |
|---|---|
| 停止中 | 停止したまま残ります。 |
| 動作中 | **動いたままで、GPU の課金が続きます。** 使わないときは `katago-gaas.exe stop` を実行してください。 |

動作中の場合は、次の注意も表示されます。

```text
[katago-gaas] 【注意】インスタンス abcd1234efgh56 は動いたままで、GPU の課金が続いています。使わないときは「停止」を実行してください
```

RTX 4090 に切り替えるには、いまのインスタンスを破棄してから、もう一度 `start` または `session` を実行します。破棄すると、KataGo とモデルの準備からやり直します。

```bat
katago-gaas.exe destroy
katago-gaas.exe session
```

切り替えをやめて RTX 3090 を使うには、`GPU` の指定を元に戻してから、もう一度実行します。

```bat
set GPU=RTX 3090
katago-gaas.exe session
```

### 予備のインスタンスを使う場合

どちらのサービスでも、[予備のインスタンスを使う](usage.ja.md#予備のインスタンスを使う)場合（`USE_SPARES=1`）は、GPU の種類が違っても終了コード 4 では終わりません。いまのインスタンスを破棄する必要はありません。

RTX 3090 のインスタンスが残っている状態で、RTX 4090 を指定して起動する例です。

```bat
set USE_SPARES=1
set GPU=RTX 4090
katago-gaas.exe session
```

| RTX 3090 のインスタンスの状態 | 起動時の動作 |
|---|---|
| 停止中 | RTX 3090 を停止したまま残し、RTX 4090 の再開を試みます。RTX 4090 のインスタンスがなければ、新しく借ります。 |
| 動作中 | RTX 4090 を指定していても、動作中の RTX 3090 をそのまま使います。 |

指定した GPU の再開を断られたら、停止中のほかのインスタンスを、GPU の種類を問わず、1 時間あたりの料金の安い順に試します。この例では RTX 3090 を試します。RTX 5090 も残していれば、それも試します。どれも断られたら、指定した GPU を新しく借ります。

| サービス | 再開を断られたインスタンスの扱い |
|---|---|
| vast.ai | 次を試す前に破棄します。破棄を確認できなければ、ほかの再開も借り直しもせず、終了コード 1 で終わります。 |
| RunPod | 停止中のまま残します。同じ種類の GPU を新しく借りて準備が終わったときだけ、古いものを破棄します。 |

動作中の場合の表示例です（抜粋）。

```text
[katago-gaas] 動作中のインスタンス abcd1234efgh56 の GPU は RTX 3090 です(選んでいる GPU: RTX 4090)。切り替えるには、「停止」を実行してから起動してください
```

RTX 4090 に切り替えるには、先に `stop` を実行してから、もう一度 `start` または `session` を実行します。

```bat
katago-gaas.exe stop
katago-gaas.exe session
```

## 破棄するインスタンスを選ぶ

`status` で、破棄したいインスタンスの ID を確かめます。RunPod で 2 台とも停止中の例です（抜粋）。

```text
[katago-gaas] インスタンス abcd1234efgh56: 停止中(RTX 4090。GPU の課金なし。ディスク料金 月 $2.00)
[katago-gaas] インスタンス wxyz5678ijkl90: 停止中(RTX 5090。GPU の課金なし。ディスク料金 月 $2.00)
```

RTX 4090 を残し、RTX 5090 だけを破棄する例です。

```bat
katago-gaas.exe destroy wxyz5678ijkl90
```

複数の ID は空白で区切ります。**ID を付けないと、選んだサービスの KataGo 用のインスタンスをすべて破棄します。**

| ID を指定したとき | 動作 |
|---|---|
| 指定した ID が KataGo 用のインスタンスの中にない | その ID のものには触れず、終了コード 1 で終わります。ほかに正しい ID も指定していれば、そちらは破棄します。 |
| 起動やほかの破棄が進行中で、選んで破棄できない | 何も破棄せず、終了コード 1 で終わります。操作が終わってから、もう一度実行してください。 |

ほかの操作と重なったときの表示です（抜粋）。

> ほかの操作(起動や破棄)が進行中のため、インスタンスを選んで破棄することはできません(何も破棄していません)。

ID を付けない場合は、進行中の起動を取りやめさせて、すべて破棄します。

## 環境変数による設定

`katago-gaas.ini` の各項目は、同じ名前の環境変数でも指定できます。環境変数の値が設定ファイルより優先されます。

| 環境変数 | 用途 |
|---|---|
| `SERVICE` | `vastai` または `runpod` を指定します。 |
| `GPU` | `RTX 3090` / `RTX 4090` / `RTX 5090` のどれかを指定します。 |
| `USE_SPARES` | どちらのサービスでも、予備を使う場合は `1`、使わない場合は `0`（既定）を指定します。 |
| `UI_LANG` | 表示の言語に `ja`（日本語）または `en`（英語）を指定します。 |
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

サービスごとの既定値、料金の単位、そのほかの項目は[設定](settings.ja.md)をご覧ください。
