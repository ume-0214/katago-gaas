# katago-gaas

katago-gaas は、Windows の PC から、GPU as a Service（時間貸しの GPU）の GPU で囲碁 AI の KataGo を動かし、LizzieYzy 経由で利用するためのツールです。
現在対応しているサービスは vast.ai だけです。
LizzieYzy を閉じると、GPU を自動で停止します。

![解析中の katago-gaas のウィンドウ](docs/images/screenshot-main.png)

## 料金と準備時間

動作中は 1 時間あたりの GPU 料金とディスク料金が掛かります。停止中はディスク料金だけが掛かります。破棄後の料金は 0 ドルです。このほか、通信量に応じた料金が掛かります。

**停止中もディスク料金が掛かります。課金を完全に止めるには「破棄」を押してください。**

借りるときに、記録欄で GPU とディスクの料金を確かめられます。

| 起動時の操作 | 準備時間の目安 |
|---|---:|
| 新しく借りる場合 | 2〜5 分程度 |
| 停止中のインスタンスを再開できた場合 | 1 分以内 |
| 再開できず、新しく借り直す場合 | 5 分前後 |

LizzieYzy が開いてから、KataGo がモデルを読み込むのにさらに約 10 秒掛かります。

料金の上限や課金の確認方法については、[料金と課金の注意](docs/billing.md)をご覧ください。

## 動作環境

| 項目 | 内容 |
|---|---|
| 対応 OS | Windows |
| 動作を確認した環境 | Windows 11（64 bit） |

## 事前準備

| 用意するもの | 説明 |
|---|---|
| vast.ai のアカウントと残高 | [vast.ai](https://vast.ai/) でアカウントを作り、チャージします。 |
| LizzieYzy | 同梱していません。[LizzieYzy の配布ページ](https://github.com/yzyray/lizzieyzy/releases)から Java 同梱の `windows64.with.java` 版をダウンロードして展開します。 |
| OpenSSH クライアント | 借りたマシンに接続するための Windows 11 標準の機能です。入っていない場合は、Windows の「オプション機能」で追加します。 |

手元の PC に KataGo を入れる必要はありません。

## セットアップ

### 入手と初回の起動

1. [Releases](https://github.com/ume-0214/katago-gaas/releases) から `katago-gaas.exe` をダウンロードします。
2. 使いたい場所に置き、ダブルクリックします。

配布する exe には、発行元を証明するコード署名がありません。
Windows が警告を表示したり、実行をブロックしたりすることがあります。

詳しくは[Windows の警告について](docs/getting-started.md#windows-の警告について)をご覧ください。

### 初期設定

LizzieYzy を閉じてから、katago-gaas の「初期設定をする」を押します。

1. **vast.ai の API キーを入力します。** API キーは、GPU を借りたり停止したりするための文字列です。「キーのページを開く」を押し、作ったキーを貼り付けます。
2. **SSH の鍵を用意します。** 借りたマシンに接続するための鍵です。この操作は自動で進みます。
3. **LizzieYzy に KataGo を登録します。** LizzieYzy のフォルダを確認し、「KataGo (vast.ai)」の登録画面で「はい」を選びます。

初期設定が終わると、「初期設定をする」が「起動」に変わります。
初期設定だけでは GPU を借りません。

画面を見ながら設定するには、[セットアップ](docs/getting-started.md)をご覧ください。

## 使い方

### 起動

1. 必要に応じて「借りる GPU:」で [GPU を選びます](docs/usage.md#gpu-を選ぶ)。
2. 「起動」を押し、LizzieYzy が開くまで待ちます。
3. 「エンジンを選択してください」と表示されたら、「KataGo (vast.ai)」をダブルクリックします。
4. LizzieYzy で解析したい棋譜を開きます。

### 停止

1. LizzieYzy を閉じます。
2. katago-gaas に「停止中(GPU の課金なし)」と表示されるまで待ちます。
3. katago-gaas のウィンドウを閉じます。続けて破棄する場合は、閉じずに次の手順へ進みます。

### 破棄

しばらく使わないときや、ディスク料金も止めたいときは、解析を終えてから次の操作をします。

1. 「破棄」を押し、確認画面で「はい」を選びます。
2. 「インスタンスなし(課金は発生していません)」と表示されるまで待ちます。

借りたマシンのディスクは消えます。手元の PC にある LizzieYzy や棋譜は残ります。

ほかにもインスタンスを借りている場合は、表示が「KataGo 用の GPU は停止中」や「KataGo 用のインスタンスなし」になります。ほかのインスタンスの課金は、vast.ai の管理画面で確かめてください。

## ドキュメント

[ドキュメントサイト](https://ume-0214.github.io/katago-gaas/)でも各ページを読めます。

- [セットアップ](docs/getting-started.md)
- [基本操作](docs/usage.md)
- [料金と課金の注意](docs/billing.md)
- [トラブルシューティング](docs/troubleshooting.md)
- [設定](docs/settings.md)
- [ファイルの場所とアンインストール](docs/files.md)
- [コマンドライン](docs/cli.md)
- [構成と処理の流れ](docs/internals.md)
- [ビルドとテスト・確認状況](docs/development.md)

## 免責

katago-gaas の利用は自己責任でお願いします。

vast.ai の利用には料金が掛かります。通信障害やプログラムの不具合などにより、GPU の停止やインスタンスの破棄ができない場合があります。

**課金の状況は、katago-gaas の表示に加えて、[vast.ai の管理画面](https://console.vast.ai/instances/)でも確かめてください。**

## ライセンス

MIT ライセンスです。[LICENSE](LICENSE) をご覧ください。

LizzieYzy と KataGo は同梱していません。それぞれのライセンスに従ってご利用ください。
