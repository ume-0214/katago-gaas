# Troubleshooting

First, check the log pane in the center of the window. Past entries are in `%LOCALAPPDATA%\katago-gaas\katago-gaas.log`.

The following table shows where to go for each provider.

| Purpose | vast.ai | RunPod |
|---|---|---|
| Create an API key | [Keys](https://cloud.vast.ai/manage-keys/) | [Settings](https://console.runpod.io/user/settings) → API Keys |
| Add funds | [Billing](https://cloud.vast.ai/billing/) | [Billing](https://console.runpod.io/user/billing) |
| Check instances | [vast.ai console](https://console.vast.ai/instances/) | [RunPod console](https://console.runpod.io/pods) |

## Initial setup and startup issues

| Symptom or message | What to do |
|---|---|
| Windows blocks the executable from running | See [What to do if Windows warns you or blocks the app](getting-started.md#what-to-do-if-windows-warns-you-or-blocks-the-app). |
| Switching providers displays `初期設定が必要です` (*Initial setup required*) | You need to enter an API key for each provider. Click the blue gear button (**Run initial setup** (初期設定をする)) in the upper-right corner or **Initial setup** (初期設定) at the bottom. |
| API キーの形が正しくありません。もう一度貼り付けてください。<br>(*Invalid API key format. Paste the key again.*) | Copy the API key you created for the selected provider again and paste it. |
| この API キーは vast.ai に受け付けられませんでした。<br>(*vast.ai rejected this API key.*)<br>or この API キーは RunPod に受け付けられませんでした。<br>(*RunPod rejected this API key.*) | Check the selected provider and the API key, then paste the key again. |
| この API キーには、必要な権限が付いていません。<br>(*This API key lacks the required permissions.*) | Create a new RunPod API key. To limit permissions, set Pods to Read/Write and both Catalog and Billing to Read. |
| You want to reenter a saved API key | Select the provider and click **Initial setup** at the bottom of the window. |
| vast.ai に接続できませんでした。<br>(*Could not connect to vast.ai.*)<br>or RunPod に接続できませんでした。<br>(*Could not connect to RunPod.*) | Check your internet connection and run **Initial setup** again. |
| vast.ai の残高がありません。<br>(*Your vast.ai account has no funds.*)<br>or RunPod の残高がありません。<br>(*Your RunPod account has no funds.*) | Add funds on the selected provider's Billing page. |
| ssh が見つかりません。<br>(*ssh was not found.*) | In Windows, go to **Optional features** (オプション機能) and add **OpenSSH Client** (OpenSSH クライアント). |
| 選んだフォルダに LizzieYzy(lizzie-yzy～.jar)がありません。<br>(*LizzieYzy (lizzie-yzy\*.jar) was not found in the selected folder.*) | Extract the LizzieYzy download and select the folder containing the `.jar` file. |
| LizzieYzy を起動するプログラム(Java)が見つかりません。<br>(*Java could not be found to start LizzieYzy.*) | Use the version of LizzieYzy with Java bundled (`windows64.with.java`). |
| katago-gaas cannot add the engine to LizzieYzy | Close LizzieYzy and run initial setup again. If instructions for adding the engine manually appear, use the command shown there. |
| LizzieYzy opens, but analysis does not start | Wait about 10 seconds for the model to load. Also check that **KataGo (katago-gaas)** is the selected engine. |
| LizzieYzy still shows the old engine name, **KataGo (vast.ai)** | The name changes automatically the next time you click **Start** (起動) in katago-gaas. If the name change fails, it does not affect analysis. |
| 設定に誤りがあるため、解析を始められません。<br>(*Invalid settings prevent analysis from starting.*) | Correct the indicated settings in `katago-gaas.ini` and click **Refresh status** (状態を更新). |
| The provider switches back after you change it in the window | Check whether the `SERVICE` environment variable is set. Environment variables take precedence over the configuration file. |
| You cannot select a GPU from **GPU to rent** (借りる GPU:) | Wait for the operation to finish. If the drop-down list displays **Specified in the configuration file** (設定ファイルの指定), see [Specify a GPU](settings.md#specify-a-gpu). |
| すでに解析セッションが動いています。先に開いているウィンドウを使ってください。<br>(*An analysis session is already running. Use the existing window.*) | Use the copy of katago-gaas you started earlier. |

## What to do if you cannot rent a GPU

If you see `条件に合う GPU が見つかりませんでした。` (*No GPU matched your rental criteria.*), check the log pane for the reason.

| Item | vast.ai | RunPod |
|---|---|---|
| Maximum rate | Check `MAX_PRICE` and `MAX_STORAGE_PRICE`. | Check `MAX_PRICE`. |
| No GPUs are available | Wait a while or select a different GPU. | Wait for a GPU to become available on Secure Cloud or select a different GPU. |
| The provider rejected the rental request | katago-gaas tries the next candidate if one is available. | Check the response in the log pane. |

RunPod may not offer the selected GPU on Secure Cloud. katago-gaas does not rent GPUs on Community Cloud.

Before changing the maximum rate, review the [rental criteria](settings.md#pricing-and-machine-requirements) and your budget.

## Resume and setup issues

| Symptom or message | What to do |
|---|---|
| The instance never resumes, so katago-gaas rents a replacement instance every time | On either provider, an instance cannot resume if another user is using its GPU. If you [set up a spare instance with a different GPU](usage.md#use-spare-instances), katago-gaas can try it before renting a replacement instance. Disk charges apply to each instance even while it is stopped. |
| A stopped instance on vast.ai disappeared on its own | Check the log pane to see whether vast.ai rejected a resume request. Rejected requests remain queued. To prevent the instance from starting later and incurring charges, katago-gaas destroys it immediately, regardless of the spare instance setting. |
| 再開できませんでした(GPU が他の利用者に使われている可能性があります)。破棄して新しく借ります<br>(*Could not resume the instance. Another user may be using the GPU. Destroying the instance and renting a replacement.*) | katago-gaas automatically destroys the instance and rents a replacement instance. Wait for KataGo setup to finish. |
| On RunPod, you see `残高が足りないため、再開できませんでした。チャージしてから、もう一度起動してください` (*Insufficient funds to resume the instance. Add funds and click Start again.*) | katago-gaas cancels the operation and leaves the instance stopped. Add funds on the [Billing page](https://console.runpod.io/user/billing) and click **Start** again. |
| SSH で接続できませんでした<br>(*Could not connect over SSH.*) | Check the following log entries for the results of the replacement rental or cleanup. If you generated a new SSH key pair, destroy the old instance before starting. |
| 自動停止のウォッチドッグが動いていません<br>(*The automatic stop watchdog is not running.*) | katago-gaas cancels setup. Check the result of the stop or destroy operation. |

## Check instance status and billing

| Symptom or message | What to do |
|---|---|
| The window reports multiple stopped instances | To keep them as spare instances, select the **Use a spare instance with a different GPU if the selected instance cannot resume** (再開できないときは別の GPU の予備を使う) checkbox. To keep only 1 instance, click [**Destroy**](usage.md#destroy-instances) (破棄), clear the checkbox for the 1 instance you want to keep, and click **Destroy selected instances** (選んだものを破棄). |
| 状態を取得できませんでした<br>(*Could not retrieve status*) | Check your internet connection and click **Refresh status**. |
| 借りる要求の結果を確認できていません<br>(*Rental outcome not yet confirmed*) | Wait a few minutes and click **Refresh status**. Follow the instructions in the log pane to click **Stop** (停止), then check the console as well. |
| A caution says that an instance on the other provider has not stopped | Switch to that provider and click **Stop** or **Destroy**. |
| A caution says that a stopped instance remains on the other provider | Disk charges apply. If you no longer need the instance, switch to that provider and click **Destroy**. |
| A caution about the other provider says `インスタンスが残っていないかを確認できませんでした` (*Could not check whether any instances remain.*) | katago-gaas cannot read that provider's API key or connect to the provider. If you also rent GPUs from that provider, check the instances in its console. |
| 【警告】停止を確認できませんでした。課金が続いている可能性があります。<br>(*Warning — Could not confirm that the instance stopped. Charges may continue.*) | **Click Destroy or open the console of the provider you used and confirm that the instance has stopped or been destroyed.** |
| 【警告】破棄を確認できませんでした。課金が続いている可能性があります。<br>(*Warning — Could not confirm that the instance was destroyed. Charges may continue.*) | **Open the console of the provider you used and check whether any instances remain.** |

If you used both providers, check both consoles.
