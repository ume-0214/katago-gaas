# GPU を借りる処理

新しく GPU を借りるときの検索条件と、借りる要求の扱いです。

## 新しく借りるときの検索条件

| 項目 | vast.ai | RunPod |
|---|---|---|
| 検索先 | `POST /v0/bundles/` | `GET /v2/catalog/gpus` |
| 候補の単位 | 貸し出しの候補ごと | GPU の種類ごと |
| GPU の数 | 1 | 1 |
| 対象 | 条件を満たすマシン | Secure Cloud だけ |
| GPU 料金の上限 | `MAX_PRICE` | `MAX_PRICE` |
| ディスク料金の上限 | `MAX_STORAGE_PRICE` | 指定しません。 |
| 国の除外 | `EXCLUDE_COUNTRIES` | 指定しません。 |
| 停止しても残るディスクの下限 | 8 GB | 10 GB |

GPU ごとの 1 時間あたりの料金の上限は、既定では次のとおりです。

| GPU | vast.ai | RunPod |
|---|---:|---:|
| `RTX 3090`（既定） | 0.30 ドル | 0.60 ドル |
| `RTX 4090` | 0.60 ドル | 1.00 ドル |
| `RTX 5090` | 0.90 ドル | 1.60 ドル |

設定項目は `katago-gaas.ini` の[料金とマシンの条件](settings.ja.md#料金とマシンの条件)で説明しています。

### vast.ai の検索条件

vast.ai の `/v0/bundles/` に送る主な検索条件です。

| API の項目 | 既定の条件 | 変更できる設定 |
|---|---|---|
| `type` | `on-demand` | — |
| `verified` | `true` | — |
| `external` | `false` | — |
| `rentable` | `true` | — |
| `gpu_name` | `RTX 3090` または `RTX 3090 Ti` | `GPU`（`GPU_NAMES` の指定を優先） |
| `num_gpus` | 1 | — |
| `reliability` | 0.99 より大きい | — |
| `disk_space` | 8 GB 以上 | `DISK_GB`（下限） |
| `allocated_storage` | 8 GB | `DISK_GB` |
| `inet_down` | 200 以上 | — |
| `direct_port_count` | 1 以上 | — |
| `cuda_max_good` | 12.8 以上 | — |
| `cpu_arch` | `amd64` | — |
| `dph_total` | GPU ごとの上限以下 | `GPU`（`MAX_PRICE` の指定を優先） |
| `storage_cost` | 0.25 ドル/GB・月以下 | `MAX_STORAGE_PRICE` |
| `geolocation` | `CN` を除外 | `EXCLUDE_COUNTRIES` |

`DISK_GB` に 8 未満の値を指定すると、8 に切り上げます。

### RunPod の検索条件

`GET /v2/catalog/gpus` に `product=POD` と `include=AVAILABILITY` を指定し、GPU の一覧と空き状況を取得します。

次の条件を満たす GPU を候補にします。

| 項目 | 条件 |
|---|---|
| GPU の名前 | `GPU` または `GPU_NAMES` で指定した名前と一致する |
| `secure` | `true` |
| `price.secure` | 0 より大きく、`MAX_PRICE` 以下 |
| `availability` | `NONE` 以外 |

`NVIDIA GeForce RTX 4090` のような GPU の ID は、先頭の `NVIDIA ` と `GeForce ` を取り除いて `RTX 4090` として照合します。カタログの `name` も照合します。

貸し出し元のマシンは選べません。候補は GPU の種類ごとに 1 件です。

### 候補を試す順序

1. vast.ai では、検索結果から `bad_machines.txt` に記録されたマシンのうち、除外期間中のものを除きます。
2. 残った候補を、次の式で計算した月額の見込みが安い順に並べます。

    ```text
    月額の見込み
     = 1 時間あたりの GPU 料金 × 月あたりの想定利用時間
     + 1 GB あたりのディスク月額 × ディスク容量
    ```

    月あたりの想定利用時間（`USAGE_HOURS_PER_MONTH`）は、既定で 20 時間です。

3. 上位 3 件までを順に試します。

RunPod では、停止中のボリュームの単価に 1 GB あたり月 0.20 ドルを使います。候補のディスク料金が同じなので、GPU の時間料金が安い順になります。

### 準備に失敗したマシンの扱い

vast.ai で新しく借りたインスタンスの準備にマシン側の原因で失敗すると、そのマシンの ID と時刻を `bad_machines.txt` に記録します。

- 時刻のある記録は、記録から 14 日間、そのマシンを候補から外します。
- 時刻のない記録は、期限を設けずにそのマシンを候補から外します。

RunPod の候補には貸し出し元のマシンの ID がないため、マシンの記録や除外は行いません。

### インスタンスを借りる要求

| 項目 | vast.ai | RunPod |
|---|---|---|
| API | `PUT /v0/asks/{id}/` | `POST /v2/pods` |
| 既定のイメージ | `nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04` | `runpod/pytorch:2.8.0-py3.11-cuda12.8.1-cudnn-devel-ubuntu22.04` |
| 起動スクリプト | `onstart` に渡します。 | コンテナの最初のコマンドとして `cmd` に渡します。 |
| SSH の公開鍵 | 初期設定でアカウントに登録します。 | `env` の `PUBLIC_KEY` に渡します。 |

RunPod に送る主な項目は次のとおりです。

| 項目 | 内容 |
|---|---|
| `name` | `KATAGO_LABEL` |
| `image` | `KATAGO_IMAGE` |
| `gpu.id` | カタログから選んだ GPU の ID |
| `gpu.count` | `1` |
| `cloud` | `SECURE` |
| `disk` | `10`（コンテナ用、GB） |
| `mounts.persistent.size` | `DISK_GB`（既定 10 GB。10 未満は 10 に切り上げます。） |
| `mounts.persistent.path` | `/workspace` |
| `ports` | `["22/tcp"]` |
| `env.PUBLIC_KEY` | 手元の SSH の公開鍵と `katago-gaas` というコメント |
| `cmd` | `bash`、`-c`、起動スクリプトとそれに続く `exec /start.sh` の 3 要素の配列 |

RunPod の起動スクリプトの処理が終わると、イメージ本来の `/start.sh` に進みます。

## 借りる要求の結果が不明なときの扱い

GPU を借りる要求の結果を、次の 3 通りに分けます。

| 判定 | vast.ai | RunPod |
|---|---|---|
| 成功 | HTTP 2xx で、JSON の `success` が `true` かつ有効な `new_contract` がある | HTTP 2xx で、JSON に有効な `id` がある |
| 拒否 | JSON オブジェクトとして読める HTTP 4xx、または HTTP 2xx で `success` が `false` | JSON オブジェクトとして読める HTTP 4xx |
| 不明 | 通信の失敗、HTTP 5xx、読めない応答、成功を示していても ID がない場合など | 通信の失敗、HTTP 5xx、読めない応答、有効な ID がない場合など |

| 判定 | 次の処理 |
|---|---|
| 成功 | 取得した ID で起動を確認します。 |
| 拒否 | 次の候補があれば試します。RunPod では応答の要約も表示します。 |
| 不明 | 次の候補を借りずに、一覧を確認します。 |

### 要求を送る前後の処理

- **要求を送る前**に、時刻と候補の ID を次のファイルの 1 行目に保存します。すでにある KataGo 用のインスタンスを残して借りる場合は、2 行目にその ID を `known abcd1234efgh56,wxyz5678ijkl90` のように記録します。記録を書き込めない場合は、要求を送りません。
- **要求を送った後**は、中断の指示があっても、応答を受け取る処理を途中で打ち切りません。

| vast.ai | RunPod |
|---|---|
| `pending_create.txt` | `pending_create_runpod.txt` |

借りる要求が拒否された場合や、結果が不明な場合は、応答の記録を `last_create_error.log` に保存します。このファイルは両方のサービスで共通です。

### 結果が不明な場合の処理

1. 約 10 秒おきに最大 6 回、インスタンスの一覧を確認します。
2. 対象のラベルで、`known` にない ID が見つかれば、そのインスタンスを使って準備を続けます。要求前からあったものだけが見えている間は、結果は不明のままです。
3. 見つからなければ、新しく借りる処理を中止します。
4. 後始末の際に 15 秒待ち、対象のラベルで、要求前にはなかったものだけを破棄しようとします。

### 記録の扱いと有効期間

| 場合 | 借りる要求の記録の扱い |
|---|---|
| 結果が判明した | 記録を削除します。 |
| 結果が分からないまま終了した | 記録を残します。 |

記録の有効期間は 10 分です。記録が有効で、要求の結果が分からない間は、そのサービスで次のように扱います。

- 新しく GPU を借りることも、停止中のインスタンスを再開することもしません。予備をオフに戻しても、`known` に記録されたものは再開しません。
- 一覧が空の場合も、要求前からあったものしか見えない場合も、課金が発生していないとは判断しません。

予備を使う設定で起動しようとすると、「確認が取れるまで、起動する操作はできません。」と表示します。

10 分を過ぎると記録は無効になります。期限が過ぎたこと自体は、サービス側で課金が発生していないことの確認にはなりません。
