# Basic operations

## Start an analysis session

The upper-right corner of the window has 3 icon-only buttons. From left to right, they are **Start** (起動), **Stop** (停止), and **Destroy** (破棄).
Hover over a button to see its name. The icon turns gray when the button is unavailable.

| Name | Icon | Color |
|---|---|---|
| **Start** | Right-pointing triangle | Green |
| **Stop** | Square | Red |
| **Destroy** | Trash can | Dark gray |
| **Run initial setup** (初期設定をする) | Gear | Blue |

Until you complete initial setup for the selected provider, the first button shows a gear (**Run initial setup**). Once you finish initial setup, it changes to a right-pointing triangle (**Start**).

1. Double-click `katago-gaas.exe`.
2. [Choose a provider](#choose-a-provider) and, if needed, [choose a GPU](#choose-a-gpu).
3. Click **Start**.
4. The window displays `GPU を準備しています…` (*Preparing the GPU…*). Wait for LizzieYzy to open.
5. If LizzieYzy displays `エンジンを選択してください` (*Select an engine*) at startup, double-click **KataGo (katago-gaas)**.
6. Open the game record you want to analyze in LizzieYzy.

The following table shows what happens when you do not use [spare instances](#use-spare-instances).

| Instance status on the selected provider | What happens when you click **Start** |
|---|---|
| Stopped, with the selected GPU model | katago-gaas tries to resume the instance. |
| Running, with the selected GPU model | katago-gaas uses that instance. |
| The GPU model differs from your selection | katago-gaas asks whether you want to [switch GPUs](#switch-gpus). |
| No instance | katago-gaas rents a new instance. |

If the provider rejects the resume request because no GPUs are available, katago-gaas destroys the instance without waiting for it to start. Once it confirms that the instance has been destroyed, it rents a new instance. For details, see [Why the same GPU may be unavailable next time](billing.md#why-the-same-gpu-may-be-unavailable-next-time).

After LizzieYzy opens, KataGo takes about 10 seconds to load the model (trained data used to evaluate positions).

If you already added the engine under its old name, **KataGo (vast.ai)**, katago-gaas automatically updates just the name the next time you click **Start**.

## Choose a provider

Before you click **Start**, select **vast.ai** or **RunPod** from **Provider** (サービス:). The default is vast.ai. On RunPod, katago-gaas uses only Secure Cloud.

Complete [initial setup](getting-started.md#initial-setup) the first time you use each provider. You cannot switch providers while an operation or analysis is in progress.

### What happens when you switch providers

katago-gaas reloads the settings for the selected provider and displays the instance status and your balance.

**Switching providers does not automatically stop or destroy instances on the previous provider.**

katago-gaas saves the selected provider in `katago-gaas.ini` (see [Settings](settings.md#specify-a-provider)).

### Check for instances on the other provider

katago-gaas checks whether any KataGo instances remain on the other provider and displays a caution in the log pane if needed.

The following table shows examples with vast.ai selected.

| Status on the other provider | Log pane message (excerpt) | What to do |
|---|---|---|
| No API key configured | No message because katago-gaas skips the check | Nothing |
| An instance has not stopped | 【注意】RunPod にも KataGo 用のインスタンスがあり、停止していません(GPU の課金が続いている可能性があります)。…<br>(*Caution — A KataGo instance on RunPod has not stopped. GPU charges may continue.*) | To stop it, switch to RunPod and click **Stop** or **Destroy**. |
| Only stopped instances remain | 注意: RunPod にも KataGo 用のインスタンスが残っています(停止中。ディスク料金 月 $2.00)。…<br>(*Caution — A stopped KataGo instance remains on RunPod. Disk charges are $2.00/month.*) | If you no longer need them, switch to RunPod and click **Destroy**. |
| An API key is configured, but katago-gaas could not check the status | 注意: RunPod にインスタンスが残っていないかを確認できませんでした。…<br>(*Caution — Could not check whether any instances remain on RunPod.*) | If you also rent GPUs on RunPod, check the RunPod console. |

## Choose a GPU

Before you click **Start**, select **RTX 3090**, **RTX 4090**, or **RTX 5090** from **GPU to rent** (借りる GPU:). If you select the default, RTX 3090, katago-gaas also looks for an RTX 3090 Ti.

![Window showing RunPod as the provider and RTX 4090 as the GPU to rent while the instance is stopped](images/screenshot-stopped.png)

The maximum rate and disk size appear to the right of the drop-down list.

| Default display with RTX 4090 selected | vast.ai | RunPod |
|---|---|---|
| Rental criteria | 料金の上限 $0.60/時 ・ ディスク 8 GB<br>(*Maximum rate $0.60/hour · Disk size 8 GB*) | 料金の上限 $1.00/時 ・ ディスク 10 GB<br>(*Maximum rate $1.00/hour · Disk size 10 GB*) |

Compare the maximum rates for each GPU in [Maximum rates for new rentals](billing.md#maximum-rates-for-new-rentals) and the measured rates and analysis speeds in [Rates and performance measurements](billing.md#rates-and-performance-measurements).

For example, if you select RTX 4090 on RunPod, katago-gaas saves `GPU=RTX 4090` in the configuration file `katago-gaas.ini`. If the maximum rate is set to its default value, the log pane displays the following message.

> 借りる GPU を RTX 4090 にしました(料金の上限 $1.00/時)。次に新しく借りるときから使います
>
> *Selected RTX 4090 at a maximum rate of $1.00/hour. This setting applies to the next new rental.*

Your GPU selection applies to both providers.

You cannot select a GPU while an operation or analysis is in progress. If the drop-down list displays **Specified in the configuration file** (設定ファイルの指定), check `GPU_NAMES` in [Settings](settings.md#pricing-and-machine-requirements).

## Switch GPUs

Selecting a different model from **GPU to rent** does not change the current instance. By default, katago-gaas asks whether you want to switch GPUs the next time you click **Start**.

If you [use spare instances](#use-spare-instances), no confirmation dialog appears. The previous instance remains stopped. If it is running, click **Stop** first.

This example shows how to switch from your current RTX 3090 to an RTX 4090 without using spare instances.

1. Select **RTX 4090** from **GPU to rent**.
2. Click **Start**.
3. Select **Yes** (はい) or **No** (いいえ) in the following confirmation dialog.

    ```text
    いまあるインスタンスの GPU は RTX 3090 です。
    選んでいる GPU は RTX 4090 です。

    いまのインスタンスを破棄して、RTX 4090 を新しく借りますか?
    (準備に数分かかります。「いいえ」を選ぶと何も変更しません)
    ```

    In English:

    ```text
    The current instance uses an RTX 3090.
    You selected an RTX 4090.

    Destroy the current instance and rent a new one with an RTX 4090?
    Setup takes a few minutes. Select No to leave everything unchanged.
    ```

| Selection | If the current instance is stopped | If the current instance is running |
|---|---|---|
| **Yes** | katago-gaas destroys the current instance and its disk, then rents a new instance with an RTX 4090.<br>KataGo setup starts over. | katago-gaas destroys the current instance and its disk, then rents a new instance with an RTX 4090.<br>KataGo setup starts over. |
| **No** | The instance remains stopped. | **The instance keeps running, and GPU charges continue.**<br>Click **Stop** if you no longer need it. |

To use the current instance after selecting **No**, change **GPU to rent** back to the original model (RTX 3090 in this example) and click **Start**.

The GPU model of a stopped instance appears at the top of the window, to the left of the disk charges.

## Use spare instances

Both vast.ai and RunPod reject resume requests if another user is using the GPU of a stopped instance.
If you keep an instance with a different GPU model as a spare instance, katago-gaas can try to resume it before renting a new instance.

| With spare instances enabled | vast.ai | RunPod |
|---|---|---|
| Instance whose resume request was rejected | **katago-gaas destroys it immediately.** It confirms that the instance has been destroyed before trying the next one. | katago-gaas leaves it stopped. It destroys the old instance only after renting a new instance with the same GPU model and completing setup. |
| Disk charges while stopped | Vary by machine. | $2.00/month per instance with 10 GB. |
| [Estimated startup time](billing.md#how-long-startup-takes) if the instance resumes | Within 1 minute | About 10–20 seconds |

### Set up a spare instance

The spare instance setting applies to both providers. It is off by default.
This example shows how to make an RTX 5090 available after using an RTX 4090.

1. Select **vast.ai** or **RunPod** from **Provider**.
2. Select the **Use a spare instance with a different GPU if the selected instance cannot resume** (再開できないときは別の GPU の予備を使う) checkbox on the right.
3. Select **RTX 4090** from **GPU to rent** and click **Start**. When you finish, close LizzieYzy and confirm that the instance has stopped.
4. Select **RTX 5090** from **GPU to rent** and click **Start**. The RTX 4090 instance remains stopped, and katago-gaas rents a new instance with an RTX 5090.
5. When you finish using the RTX 5090, close LizzieYzy and confirm that the instance has stopped. From then on, whichever GPU you select, the other instance serves as a spare.

You can use any GPU model for a spare instance. If you follow the same steps to add an RTX 3090, all 3 models can serve as spare instances. In that case, katago-gaas tries the selected GPU first. If the provider rejects the resume request, katago-gaas tries the remaining 2 instances in order of increasing cost.

Selecting the checkbox alone does not rent a new instance. As a rule of thumb, keep 1 instance per GPU model. Only 1 instance runs at a time.

When you select the checkbox on vast.ai, the following caution appears on the third line of the log pane.

> vast.ai では、再開を断られたインスタンスは残さずに破棄します(後からひとりでに起動して課金が始まるのを防ぐためです)
>
> *On vast.ai, katago-gaas destroys instances after a rejected resume request to prevent them from starting later and incurring charges.*

### What happens when you click Start

| Instance status | What happens |
|---|---|
| An instance is running | katago-gaas uses it even if its GPU differs from your selection. To switch, click **Stop**, confirm that the instance has stopped, and click **Start**. |
| An instance with the selected GPU is stopped | katago-gaas tries to resume that instance first. |
| The provider rejected the resume request because no GPUs are available | katago-gaas tries the other stopped instances in order of increasing hourly GPU rate. |
| The provider rejected all resume requests | katago-gaas rents a new instance with the selected GPU. |
| You do not yet have an instance with the selected GPU | katago-gaas first tries to rent a new instance with the selected GPU. If there are no candidates or setup fails on every candidate, it tries the other stopped instances. |

When vast.ai rejects a resume request, the log pane displays the following message.

> 再開を断られました(GPU がほかの利用者に使われています)。vast.ai では、断られた再開が後からひとりでに始まるので、このインスタンスは破棄します
>
> *Resume request rejected because another user is using the GPU. Destroying this instance because vast.ai may start it automatically later.*

If katago-gaas cannot confirm that the instance has been destroyed, it cancels startup without trying to resume another spare instance or renting a replacement instance. Check the [vast.ai console](https://console.vast.ai/instances/).

### Check GPU and disk charges

**If analysis runs on a different GPU model from the one you selected, both the cost and analysis speed change.** During analysis, the window displays the GPU model and rate actually in use, if available.

The following examples show what appears when you select RTX 4090 on RunPod and katago-gaas resumes a spare instance with an RTX 5090.

| Where to look | Example display (excerpt) |
|---|---|
| Log pane | 選んでいる GPU(RTX 4090)とは違う種類のインスタンスを起動しました<br>(*Started an instance with a different GPU from the selected RTX 4090.*) |
| Top of the window during analysis | `経過 0:09 ・ RTX 5090 $1.390/時`<br>(*Elapsed time 0:09 · RTX 5090 $1.390/hour*) |

**Disk charges apply to each instance even while it is stopped.**

| Examples of disk charges while stopped | vast.ai (8 GB per instance) | RunPod (10 GB per instance) |
|---|---|---|
| 1 instance | One machine cost $0.11/month and another cost $1.60/month. | $2.00/month |
| 2 instances | $1.71/month for these 2 machines | $4.00/month |

| When both instances are stopped on RunPod | Example display (excerpt) |
|---|---|
| Log pane | 停止中はディスク料金(2 台で月 $4.00)だけ掛かります。<br>(*Only disk charges apply while stopped ($4.00/month for 2 instances).*) |
| Top of the window | RTX 4090・RTX 5090 の 2 台 ・ ディスク料金 月 $4.00 ・ 残高 $…<br>(*2 instances with RTX 4090 and RTX 5090 GPUs · Disk charges $4.00/month · Balance $…*) |

### Turn off spare instances

Clearing the checkbox leaves the spare instances in place. If you have multiple stopped instances, you cannot start an analysis session. The log pane displays the following message.

> label=katago のインスタンスが複数あります。「破棄」を実行してからやり直してください:
>
> *Multiple instances have the label katago. Run Destroy and try again.*

1. Clear the **Use a spare instance with a different GPU if the selected instance cannot resume** checkbox.
2. If you have multiple instances, click [**Destroy**](#destroy-instances), **clear the checkbox for the 1 instance you want to keep**, and click **Destroy selected instances** (選んだものを破棄).
3. Select the GPU of the instance you kept from **GPU to rent** and click **Start**.

## Stop the GPU

1. Close LizzieYzy.
2. katago-gaas displays `GPU を停止しています…` (*Stopping the GPU…*).
3. Wait until you see `停止中(GPU の課金なし)` (*Stopped (no GPU charges)*).
4. Close the katago-gaas window. If you also want to destroy the instance, leave the window open and follow the steps in [Destroy instances](#destroy-instances).

**The GPU may still be running immediately after you close LizzieYzy. Wait until katago-gaas confirms that it has stopped.**

## Interrupt startup or analysis

Click **Stop** to interrupt GPU setup or analysis at any time.

After sending a resume request to vast.ai, katago-gaas waits up to 30 seconds for a response even if you click **Stop**. If vast.ai rejects the resume request, katago-gaas destroys that instance.

If LizzieYzy is already open, it stays open. Save any unsaved game records or other work in LizzieYzy.

If you try to close the katago-gaas window during analysis, the following confirmation dialog appears.

> 解析セッションの途中です。
>
> GPU を停止して終了しますか?  
> (LizzieYzy が開いていれば、そのまま残ります)
>
> *An analysis session is in progress.*
>
> *Stop the GPU and exit?*  
> *LizzieYzy will stay open if it is already running.*

If you select **Yes**, the katago-gaas window closes automatically after katago-gaas confirms that the GPU has stopped.

## Destroy instances

Use this option if you do not plan to use an instance for a while or want to stop disk charges as well.

1. If analysis is in progress, close LizzieYzy first and confirm that the GPU has stopped. If you closed the katago-gaas window, reopen it.
2. From **Provider**, select the provider that has the instances you want to destroy.
3. Click **Destroy**.
4. If you have only 1 instance, select **Yes** in the confirmation dialog. Select **No** to cancel. If you have 2–16 instances, follow the steps below to choose which ones to destroy.
5. If you destroyed all instances, wait until you see `インスタンスなし(課金は発生していません)` (*No instances (no charges)*). If you kept some instances, check the log pane for the number of remaining instances and their cost.

If you have 2–16 KataGo instances, the **Destroy instances** (インスタンスの破棄) window opens. You can choose which instances to destroy on either provider, regardless of the spare instance setting.

![Destroy instances window listing 2 instances with an RTX 5090 and an RTX 4090](images/screenshot-destroy-pick.png)

1. Check the GPU model, status, disk charges, and ID. For example, you might see `RTX 4090 ・ 停止中 ・ ディスク料金 月 $2.00 ・ abcd1234efgh56` (*RTX 4090 · Stopped · Disk charges $2.00/month · abcd1234efgh56*).
2. **All checkboxes are selected by default. Clear the checkboxes for the instances you want to keep.** To destroy all instances, leave all checkboxes selected.
3. Make sure only the instances you want to destroy are selected, then click **Destroy selected instances**. Click **Cancel** (キャンセル) to cancel.

The following example shows the log pane after you destroy just 1 of 2 instances.

> 選んだインスタンスの破棄を確認しました。KataGo 用のインスタンスは 1 台残っています(停止中。ディスク料金 月 $2.00)。残高: $…
>
> *Confirmed that the selected instance was destroyed. One stopped KataGo instance remains. Disk charges are $2.00/month. Balance $…*

If you have 17 or more instances or katago-gaas cannot retrieve the instance list, a confirmation dialog asks whether to destroy all instances. **Select No if you want to keep any of them.** If you have 17 or more instances, you can [specify their IDs on the command line](cli.md#choose-which-instances-to-destroy) to destroy individual instances.

Destroying an instance deletes the rented machine's disk, including KataGo and the model stored on it. LizzieYzy and your game records remain on your PC.

If you also rent other instances from the selected provider, the window displays `KataGo 用の GPU は停止中` (*KataGo GPU stopped*) or `KataGo 用のインスタンスなし` (*No KataGo instances*). Check the provider's console for charges on the other instances.

If you have instances on both providers, switch providers and click **Destroy** on each one.

## When to stop or destroy an instance

| | **Stop** | **Destroy** |
|---|---|---|
| Action | Close LizzieYzy or click **Stop** | Click **Destroy** |
| GPU charges | Stop | Stop |
| Disk charges | **Continue** | Stop |
| KataGo and the model | Kept | Deleted |
| Next startup | katago-gaas tries to resume the instance | katago-gaas rents a new instance |

What remains while an instance is stopped depends on the provider.

| vast.ai | RunPod |
|---|---|
| The rented machine's disk remains. | The `/workspace` volume remains. The container disk is deleted. |

If katago-gaas cannot confirm that an instance has stopped, it automatically tries to destroy the instance to prevent ongoing charges.

For startup times the next time you use katago-gaas, see [How long startup takes](billing.md#how-long-startup-takes).

## Understand the main window

The upper-left corner of the window displays the current status for the selected provider in bold. The 3 [icon-only buttons](#start-an-analysis-session) are to its right.
Additional information such as elapsed time, cost, and balance appears below the status.

| Status display | Meaning |
|---|---|
| 初期設定が必要です<br>(*Initial setup required*) | Click the blue gear button (**Run initial setup**) in the upper-right corner or **Initial setup** (初期設定) at the bottom. |
| 初期設定をしています…<br>(*Running initial setup…*) | katago-gaas is setting up the API key, SSH key pair, and LizzieYzy. |
| 状態を確認しています…<br>(*Checking status…*) | katago-gaas is contacting the selected provider. |
| インスタンスなし(課金は発生していません)<br>(*No instances (no charges)*) | You have no instances in your account with the selected provider. |
| KataGo 用のインスタンスなし<br>(*No KataGo instances*) | You have no KataGo instances, but you have other instances. Check the console for charges on those instances. |
| GPU を準備しています…<br>(*Preparing the GPU…*) | katago-gaas is renting a GPU or resuming a stopped instance. |
| 解析中(LizzieYzy を閉じると GPU を停止します)<br>(*Analyzing (close LizzieYzy to stop the GPU)*) | katago-gaas is starting LizzieYzy for analysis or using it for analysis. |
| GPU を停止しています…<br>(*Stopping the GPU…*) | katago-gaas is checking whether the GPU has stopped. |
| 停止中(GPU の課金なし)<br>(*Stopped (no GPU charges)*) | The disk containing KataGo and the model remains. The window also displays the monthly disk charges. |
| KataGo 用の GPU は停止中<br>(*KataGo GPU stopped*) | Your KataGo instances are stopped, but you have other instances. Check the console for charges on those instances. |
| GPU が動いています(課金中)<br>(*GPU running (charges apply)*) | katago-gaas has not confirmed that a GPU has stopped. Click **Stop** if you have finished using it. |
| インスタンスを確認しています…<br>(*Checking instances…*) | katago-gaas is retrieving the instance list before destruction. |
| インスタンスを破棄しています…<br>(*Destroying instances…*) | katago-gaas is checking whether the instances and their disks have been deleted. |
| 停止中のインスタンスが 2 件あります<br>(*2 stopped instances*) | Spare instances are disabled, and you have multiple stopped instances. Use [**Destroy**](#destroy-instances) to keep only 1 instance before starting. |
| 借りる要求の結果を確認できていません<br>(*Rental outcome not yet confirmed*) | katago-gaas does not yet know whether the GPU rental succeeded. |
| 状態を取得できませんでした<br>(*Could not retrieve status*) | katago-gaas could not retrieve the status from the selected provider. |

Below the additional information are 2 drop-down lists.

| Drop-down list | Purpose |
|---|---|
| **Provider** | Select **vast.ai** or **RunPod**. With either provider, **Use a spare instance with a different GPU if the selected instance cannot resume** appears on the right. |
| **GPU to rent** | Select a GPU model. The maximum rate and disk size appear on the right. |

The log pane below the drop-down lists displays the activity log with timestamps. It also displays cautions if instances remain on the other provider.

The buttons at the bottom have the following functions.

| Button | Purpose |
|---|---|
| **Initial setup** | Starts initial setup for the selected provider. If you have already completed setup, you can reenter your API key. |
| **Refresh status** (状態を更新) | Reloads the settings and requests the current status and balance. |

The button that opens the console changes depending on the selected provider.

| Item | vast.ai | RunPod |
|---|---|---|
| Button | **vast.ai console** (vast.ai の管理画面) | **RunPod console** (RunPod の管理画面) |
| Page that opens in your browser | [Instance list](https://console.vast.ai/instances/) | [Pods list](https://console.runpod.io/pods) |
