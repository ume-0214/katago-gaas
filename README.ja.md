# katago-gaas

[English](README.md) | 日本語

katago-gaas は、Windows の PC から、GPU as a Service（時間貸しの GPU）の GPU で囲碁 AI の KataGo を動かし、LizzieYzy 経由で利用するためのツールです。
LizzieYzy を閉じると、GPU を自動で停止します。
ウィンドウとコマンドのメッセージは、日本語か英語で表示できます。

![RunPod の RTX 4090 で解析中の katago-gaas のウィンドウ](docs/images/screenshot-main.ja.png)

## 対応サービス

| サービス | 備考 |
|---|---|
| [vast.ai](https://vast.ai/) | |
| [RunPod](https://www.runpod.io/) | Secure Cloud だけを使います。 |

使うサービスは、ウィンドウの「サービス:」で選びます。

## 料金と準備時間

**停止中もディスク料金が掛かります。課金を完全に止めるには「破棄」を押してください。**

| 項目 | vast.ai | RunPod |
|---|---|---|
| 動作中 | GPU 料金とディスク料金 | GPU 料金とストレージ料金 |
| 停止中 | ディスク料金 | ボリューム料金（10 GB で月 2.00 ドル） |
| 破棄後 | 0 ドル | 0 ドル |
| 新しく借りるときの準備時間の目安 | 1〜5 分程度 | 20 秒〜1 分程度 |
| 再開できたときの準備時間の目安 | 1 分以内 | 10〜20 秒程度 |

GPU に空きがなく再開を断られると、既定では起動を待たずに破棄して新しく借ります。

料金の上限や準備時間の実測については、[料金と課金の注意](docs/billing.ja.md)をご覧ください。

## 動作環境

| 項目 | 内容 |
|---|---|
| 対応 OS | Windows |
| 動作を確認した環境 | Windows 11（64 bit） |

## 事前準備

| 用意するもの | 説明 |
|---|---|
| 使うサービスのアカウントと残高 | [vast.ai](https://vast.ai/) または [RunPod](https://www.runpod.io/) でアカウントを作り、チャージします。 |
| LizzieYzy | 同梱していません。[LizzieYzy の配布ページ](https://github.com/yzyray/lizzieyzy/releases)から Java 同梱の `windows64.with.java` 版をダウンロードして展開します。 |
| OpenSSH クライアント | 借りたマシンに接続するための Windows 11 標準の機能です。入っていない場合は、Windows の「オプション機能」で追加します。 |

手元の PC に KataGo を入れる必要はありません。

## セットアップ

### 入手と初回の起動

1. [Releases](https://github.com/ume-0214/katago-gaas/releases) から `katago-gaas.exe` をダウンロードします。
2. 使いたい場所に置き、ダブルクリックします。

配布する exe には、発行元を証明するコード署名がありません。
Windows が警告を表示したり、実行をブロックしたりすることがあります。

詳しくは[Windows の警告について](docs/getting-started.ja.md#windows-の警告について)をご覧ください。

### 初期設定

LizzieYzy を閉じてから、次の操作をします。

1. 「サービス:」で vast.ai または RunPod を選び、右上の青い歯車のボタン（初期設定をする）か、左下の青い歯車のボタン（初期設定）を押します。
2. 「キーのページを開く」を押し、選んだサービスで作った API キーを貼り付けます。
3. SSH の鍵が自動で用意されるまで待ちます。
4. LizzieYzy のフォルダを確認し、「KataGo (katago-gaas)」の登録画面で「はい」を選びます。

初期設定が終わると、右上の歯車のボタンが右向きの三角（起動）に変わります。初期設定だけでは GPU を借りません。

両方のサービスを使う場合は、それぞれの API キーを入力してください。

詳しい手順は[セットアップ](docs/getting-started.ja.md)をご覧ください。

## 使い方

ウィンドウ右上のボタンは絵柄だけです。左から「起動」（緑の右向きの三角）、「停止」（赤い四角）、「破棄」（濃い灰色のごみ箱）です。
マウスを載せると、ボタンの名前が表示されます。

### 起動

1. 「サービス:」と「借りる GPU:」で[サービスと GPU を選びます](docs/usage.ja.md#サービスを選ぶ)。
2. 「起動」を押し、LizzieYzy が開くまで待ちます。
3. 「エンジンを選択してください」と表示されたら、「KataGo (katago-gaas)」をダブルクリックします。
4. LizzieYzy で解析したい棋譜を開きます。

どちらのサービスでも、再開できないときに[別の GPU の予備を使う](https://ume-0214.github.io/katago-gaas/ja/usage/#予備のインスタンスを使う)こともできます。

**vast.ai では、予備を使う場合も、再開を断られたインスタンスをその場で破棄します。** 後からひとりでに起動して GPU の課金が始まるのを防ぐためです。

以前の名前「KataGo (vast.ai)」で登録済みの場合は、次に「起動」を押したときに名前だけが自動で変わります。

### 停止

1. LizzieYzy を閉じます。
2. katago-gaas に「停止中(GPU の課金なし)」と表示されるまで待ちます。
3. katago-gaas のウィンドウを閉じます。続けて破棄する場合は、閉じずに次の手順へ進みます。

### 破棄

しばらく使わないときや、ディスク料金も止めたいときに使います。

1. 「破棄」を押し、1 台なら確認画面で「はい」を選びます。2〜16 台なら、破棄するものを選んで「選んだものを破棄」を押します。
2. すべて破棄した場合は「インスタンスなし(課金は発生していません)」と表示されるまで待ちます。

借りたマシンのディスクは消えます。手元の PC にある LizzieYzy や棋譜は残ります。

**サービスを切り替えても、切り替える前のインスタンスは停止も破棄もされません。** 両方を使った場合は、それぞれのサービスで状態を確かめてください。

## ドキュメント

[ドキュメントサイト](https://ume-0214.github.io/katago-gaas/ja/)でも各ページを読めます。

- [セットアップ](docs/getting-started.ja.md)
- [基本操作](docs/usage.ja.md)
- [料金と課金の注意](docs/billing.ja.md)
- [トラブルシューティング](docs/troubleshooting.ja.md)
- [設定](docs/settings.ja.md)
- [ファイルの場所とアンインストール](docs/files.ja.md)
- [コマンドライン](docs/cli.ja.md)
- [構成と処理の流れ](docs/internals.ja.md)
- [GPU を借りる処理](docs/internals-renting.ja.md)
- [KataGo の準備とウォッチドッグ](docs/internals-instance.ja.md)
- [停止と破棄の確認](docs/internals-stopping.ja.md)
- [ビルドとテスト・確認状況](docs/development.ja.md)

## 免責

katago-gaas の利用は自己責任でお願いします。

GPU を借りると料金が掛かります。通信障害やプログラムの不具合などにより、GPU の停止やインスタンスの破棄ができない場合があります。

**課金の状況は、katago-gaas の表示に加えて、[vast.ai の管理画面](https://console.vast.ai/instances/)や [RunPod の管理画面](https://console.runpod.io/pods)でも確かめてください。**

## ライセンス

MIT ライセンスです。[LICENSE](LICENSE) をご覧ください。

LizzieYzy と KataGo は同梱していません。それぞれのライセンスに従ってご利用ください。
