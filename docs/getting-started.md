# セットアップ

## 動作環境

| 項目 | 内容 |
|---|---|
| 対応 OS | Windows |
| 動作を確認した環境 | Windows 11（64 bit） |

## 事前準備

| 用意するもの | 説明 |
|---|---|
| vast.ai のアカウントと残高 | [vast.ai](https://vast.ai/) でアカウントを作り、[Billing ページ](https://cloud.vast.ai/billing/)でチャージしてください。 |
| LizzieYzy | 同梱していないので、[LizzieYzy の配布ページ](https://github.com/yzyray/lizzieyzy/releases)から Java 同梱の `windows64.with.java` 版を別にダウンロードして展開してください。確認に使った版は 2.5.3 です。 |
| OpenSSH クライアント | Windows 11 標準の機能です。借りたマシンに接続するために使います。 |

SSH は、離れた場所にあるコンピューターと暗号化した通信をする仕組みです。接続の設定は katago-gaas が行います。

OpenSSH クライアントでは、次の 2 つのファイルを使います。

- `C:\Windows\System32\OpenSSH\ssh.exe`
- `C:\Windows\System32\OpenSSH\ssh-keygen.exe`

入っていない場合は、Windows の「オプション機能」で「OpenSSH クライアント」を追加してください。

手元の PC に KataGo を入れる必要はありません。WSL や vast.ai のコマンドも不要です。

## 入手と初回の起動

1. このリポジトリの Releases から `katago-gaas.exe` をダウンロードします。
2. `katago-gaas.exe` を使いたい場所に置きます。
3. ダブルクリックすると「katago-gaas」というウィンドウが開きます。

インストーラーはありません。katago-gaas 本体は exe ファイル 1 つです。

### Windows の警告について

配布する exe には、発行元を証明するコード署名がありません。

| Windows の機能 | ダウンロードした exe を実行したときの動作 |
|---|---|
| SmartScreen | 警告を表示することがあります。 |
| Windows 11 の「スマート アプリ コントロール」 | オンの PC では、実行がブロックされることがあります。 |

動作確認に使った PC では、次のメッセージが表示されました。

> 組織の Device Guard ポリシーによってブロックされました

スマート アプリ コントロールは、一度オフにすると、Windows を初期化または再インストールしない限りオンに戻せない場合があります。

[Microsoft の説明](https://support.microsoft.com/ja-jp/windows/security/threat-malware-protection/smart-app-control-frequently-asked-questions)を確認のうえ、オフにするかどうかはご自身で判断してください。

ソースコードを確認して、自分で exe を作ることもできます。手順は「[ビルドとテスト](development.md#ビルドとテスト)」にあります。

## 初期設定

LizzieYzy を開いている場合は、先に閉じてください。

katago-gaas の「初期設定をする」を押すと、次の 3 つの設定が始まります。

### 1. vast.ai の API キーを入力する

API キーは、katago-gaas があなたのアカウントで GPU を借りたり、停止したりするための文字列です。

![vast.ai の API キーを入力するウィンドウ](images/screenshot-apikey.png)

1. 「キーのページを開く」を押します。
2. ブラウザーで開いた vast.ai の [Keys ページ](https://cloud.vast.ai/manage-keys/)で API キーを作ります。
3. 作ったキーをコピーして、katago-gaas の入力欄に貼り付けます。
4. 「OK」を押します。

katago-gaas は vast.ai に問い合わせて、キーが使えることを確かめます。

キーは、この PC のあなたの Windows アカウントでだけ復号できる形で保存します。ほかの人には教えないでください。

### 2. SSH の鍵を作る

この操作は自動で進みます。

katago-gaas は、借りたマシンに接続するときに使う 2 種類の鍵を用意します。

- 秘密鍵は手元の PC に保存します。
- 公開鍵は vast.ai のアカウントに登録します。

すでに鍵がある場合は、その鍵を使います。

### 3. LizzieYzy に KataGo を登録する

1. katago-gaas が LizzieYzy のフォルダを探します。
2. 「LizzieYzy が見つかりました。これを使いますか?」と表示されたら、フォルダを確認します。
3. 自動で見つからなかった場合は、`lizzie-yzy` で始まり `.jar` で終わるファイルが入ったフォルダを選びます。
4. エンジン「KataGo (vast.ai)」の登録を確認する画面で「はい」を選びます。

エンジンとは、LizzieYzy から呼び出して局面を解析するプログラムのことです。

- ほかのエンジンが登録されている場合は、「KataGo (vast.ai)」を起動時に使うかどうかを選べます。「いいえ」を選んだ場合は、解析するときに LizzieYzy のエンジンの一覧から選んでください。
- エンジンの登録時に、LizzieYzy の設定ファイル `config.txt` を変更します。元のファイルがある場合は、変更前の内容を `config.txt.katago-gaas.bak` に 1 度だけ控えます。

初期設定が終わると、「初期設定をする」が「起動」に変わります。初期設定だけでは GPU を借りません。
