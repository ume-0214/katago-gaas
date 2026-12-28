# katago-gaas

katago-gaas は、Windows の PC から、GPU as a Service（時間貸しの GPU）の GPU で囲碁 AI の KataGo を動かし、LizzieYzy 経由で利用するためのツールです。
対応しているサービスは vast.ai と RunPod で、使うサービスをウィンドウで選べます。
LizzieYzy を閉じると、GPU を自動で停止します。
ウィンドウとコマンドのメッセージは、日本語か英語で表示できます。

![RunPod の RTX 4090 で解析中の katago-gaas のウィンドウ](images/screenshot-main.png)

## 課金についての注意

GPU を停止しても、次回のために KataGo とモデルを保存したディスクが残ります。

**停止中もディスク料金が掛かります。課金を完全に止めるには「破棄」を押してください。**

サービスを切り替えても、切り替える前のインスタンスは停止も破棄もされません。

停止や破棄を確認できなかった場合は、使ったサービスの管理画面（[vast.ai](https://console.vast.ai/instances/) / [RunPod](https://console.runpod.io/pods)）で状態を確かめてください。

## ダウンロード

[GitHub の Releases](https://github.com/ume-0214/katago-gaas/releases) から `katago-gaas.exe` をダウンロードしてください。
