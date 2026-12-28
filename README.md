# katago-gaas

English | [日本語](README.ja.md)

katago-gaas lets you use the Go AI KataGo through LizzieYzy on your Windows PC. KataGo runs on a GPU rented by the hour (GPU as a Service).
When you close LizzieYzy, katago-gaas automatically stops the GPU.

![The katago-gaas window during analysis on an RTX 4090 on RunPod](docs/images/screenshot-main.png)

The window and its messages are in Japanese. This documentation quotes them as displayed and adds English translations.

## Supported providers

| Provider | Notes |
|---|---|
| [vast.ai](https://vast.ai/) | |
| [RunPod](https://www.runpod.io/) | Only Secure Cloud is used. |

Select a provider from the **Provider** (サービス:) drop-down list in the window.

## Costs and startup times

**Disk charges still apply while the instance is stopped. To stop all charges, click Destroy (破棄).**

| Item | vast.ai | RunPod |
|---|---|---|
| Running | GPU charges and disk charges | GPU charges and storage charges |
| Stopped | Disk charges | Volume charges ($2.00/month for 10 GB) |
| After destruction | $0 | $0 |
| Estimated startup time for a new rental | About 1–5 minutes | About 20 seconds to 1 minute |
| Estimated startup time on a successful resume | Within 1 minute | About 10–20 seconds |

If the provider rejects the resume request because no GPUs are available, katago-gaas destroys the instance and rents a new one by default, without waiting for the original instance to start.

For maximum rates and measured startup times, see [Costs and billing risks](docs/billing.md).

## System requirements

| Item | Details |
|---|---|
| Supported operating system | Windows |
| Tested environment | Windows 11 (64-bit) |

## What you need before you start

| What you need | Description |
|---|---|
| An account with funds on your chosen provider | Create an account on [vast.ai](https://vast.ai/) or [RunPod](https://www.runpod.io/) and add funds. |
| LizzieYzy | LizzieYzy is not bundled with katago-gaas. Download the `windows64.with.java` version, which includes Java, from the [LizzieYzy releases page](https://github.com/yzyray/lizzieyzy/releases) and extract it. |
| **OpenSSH Client** (OpenSSH クライアント) | This built-in Windows 11 feature lets you connect to the rented machine. If it is missing, add it under **Optional features** (オプション機能) in Windows. |

You do not need to install KataGo on your PC.

## Setup

### Download and run katago-gaas for the first time

1. Download `katago-gaas.exe` from [Releases](https://github.com/ume-0214/katago-gaas/releases).
2. Put it in the folder of your choice and double-click it.

The distributed executable has no code signature to verify the publisher.
Windows may display a warning or block the executable from running.

For details, see [What to do if Windows warns you or blocks the app](docs/getting-started.md#what-to-do-if-windows-warns-you-or-blocks-the-app).

### Initial setup

Close LizzieYzy before following these steps.

1. Select **vast.ai** or **RunPod** from **Provider**. Click the blue gear button, **Run initial setup** (初期設定をする), in the upper right or **Initial setup** (初期設定) at the bottom.
2. Click **Open API keys page** (キーのページを開く) and paste the API key you created with the selected provider.
3. Wait for katago-gaas to set up the SSH key pair automatically.
4. Check the LizzieYzy folder and select **Yes** (はい) in the confirmation dialog to add **KataGo (katago-gaas)**.

When initial setup is complete, the gear button changes to a right-pointing triangle, **Start** (起動). Initial setup alone does not rent a GPU.

If you use both providers, enter an API key for each.

For detailed instructions, see [Setup](docs/getting-started.md).

## How to use katago-gaas

The buttons in the upper right of the window show only icons. From left to right, they are **Start** (green right-pointing triangle), **Stop** (停止) (red square), and **Destroy** (dark gray trash can).
Hover over a button to see its name.

### Start an analysis session

1. [Choose a provider and GPU](docs/usage.md#choose-a-provider) using **Provider** and **GPU to rent** (借りる GPU:).
2. Click **Start** and wait for LizzieYzy to open.
3. If you see `エンジンを選択してください` (*Select an engine*), double-click **KataGo (katago-gaas)**.
4. Open the game record you want to analyze in LizzieYzy.

With either provider, you can also [use a spare instance with a different GPU](https://ume-0214.github.io/katago-gaas/usage/#use-spare-instances) if the selected instance cannot resume.

**On vast.ai, katago-gaas immediately destroys an instance if the provider rejects the resume request, even when you use spare instances.** This prevents the instance from starting automatically later and incurring GPU charges.

If you already added the engine under its previous name, **KataGo (vast.ai)**, katago-gaas automatically updates only the name the next time you click **Start**.

### Stop the GPU

1. Close LizzieYzy.
2. Wait until katago-gaas displays `停止中(GPU の課金なし)` (*Stopped (no GPU charges)*).
3. Close the katago-gaas window. If you also want to destroy the instance, leave the window open and continue to the next section.

### Destroy instances

Use this option if you will not be using the instance for a while or want to stop disk charges as well.

1. Click **Destroy**. If you have 1 instance, select **Yes** in the confirmation dialog. If you have 2–16 instances, select the ones to destroy and click **Destroy selected instances** (選んだものを破棄).
2. If you destroyed all instances, wait until you see `インスタンスなし(課金は発生していません)` (*No instances (no charges)*).

This deletes the disk on the rented machine. LizzieYzy and your game records remain on your PC.

**Switching providers does not stop or destroy instances on the previous provider.** If you have used both providers, check the status on each one.

## Documentation

You can also read these pages on the [documentation site](https://ume-0214.github.io/katago-gaas/).

- [Setup](docs/getting-started.md)
- [Basic operations](docs/usage.md)
- [Costs and billing risks](docs/billing.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Settings](docs/settings.md)
- [File locations and uninstallation](docs/files.md)
- [Command line](docs/cli.md)
- [Architecture and workflow](docs/internals.md)
- [How katago-gaas rents a GPU](docs/internals-renting.md)
- [KataGo setup and the watchdog](docs/internals-instance.md)
- [How katago-gaas confirms stop and destroy operations](docs/internals-stopping.md)
- [Build instructions and test coverage](docs/development.md)

## Disclaimer

Use katago-gaas at your own risk.

Renting a GPU incurs charges. Network failures, software bugs, or other issues may prevent katago-gaas from stopping the GPU or destroying the instance.

**Check your billing status in the [vast.ai console](https://console.vast.ai/instances/) or [RunPod console](https://console.runpod.io/pods) as well as in katago-gaas.**

## License

katago-gaas is available under the MIT License. See [LICENSE](LICENSE).

LizzieYzy and KataGo are not bundled with katago-gaas. Follow their respective licenses when using them.
