# katago-gaas

katago-gaas は、Windows の PC から、GPU as a Service（時間貸しの GPU）の GPU で囲碁 AI の KataGo を動かし、LizzieYzy 経由で利用するためのツールです。
現在対応しているサービスは vast.ai だけです。
LizzieYzy を閉じると、GPU を自動で停止します。

![解析中の katago-gaas のウィンドウ](images/screenshot-main.png)

## 課金についての注意

GPU を停止しても、次回のために借りたマシンのディスクが残ります。**停止中もディスク料金が掛かります。課金を完全に止めるには「破棄」を押してください。** 停止や破棄を確認できなかった場合は、[vast.ai の管理画面](https://console.vast.ai/instances/)で状態を確かめてください。

## ダウンロード

[GitHub の Releases](https://github.com/ume-0214/katago-gaas/releases) から `katago-gaas.exe` をダウンロードしてください。
