# Setup

## System requirements

| Item | Details |
|---|---|
| Supported operating system | Windows |
| Tested environment | Windows 11 (64-bit) |

## Supported providers

| Provider | Create an account | Add funds | Notes |
|---|---|---|---|
| vast.ai | [vast.ai](https://vast.ai/) | [Billing page](https://cloud.vast.ai/billing/) | |
| RunPod | [RunPod](https://www.runpod.io/) | [Billing page](https://console.runpod.io/user/billing) | katago-gaas rents only Secure Cloud GPUs in RunPod data centers. It does not use Community Cloud. |

Create an account with the provider you want to use and add funds.

## What you need before you start

Make sure you have the following on your PC.

| What you need | Description |
|---|---|
| LizzieYzy | LizzieYzy is not bundled with katago-gaas. Download the `windows64.with.java` version, which includes Java, from the [LizzieYzy releases page](https://github.com/yzyray/lizzieyzy/releases) and extract it. The version used for testing was 2.5.3. |
| **OpenSSH Client** (OpenSSH クライアント) | This is a built-in Windows 11 feature. katago-gaas uses it to connect to the rented machine. |

SSH lets you communicate with a remote computer over an encrypted connection. katago-gaas configures the connection settings for you.

**OpenSSH Client** uses the following 2 files.

- `C:\Windows\System32\OpenSSH\ssh.exe`
- `C:\Windows\System32\OpenSSH\ssh-keygen.exe`

If these files are missing, add **OpenSSH Client** under **Optional features** (オプション機能) in Windows.

You do not need to install KataGo on your PC. You also do not need WSL or provider-specific commands.

## Download and run katago-gaas for the first time

1. Download `katago-gaas.exe` from [Releases](https://github.com/ume-0214/katago-gaas/releases).
2. Put `katago-gaas.exe` in the folder of your choice.
3. Double-click it to open the **katago-gaas** window.

There is no installer. katago-gaas is a single standalone executable.

### What to do if Windows warns you or blocks the app

The distributed executable has no code signature to verify the publisher.

| Windows feature | What happens when you run the downloaded executable |
|---|---|
| SmartScreen | It may display a warning. |
| **Smart App Control** (スマート アプリ コントロール) in Windows 11 | If enabled on your PC, it may block the executable from running. |

The following message appeared on the PC used for functional testing.

> 組織の Device Guard ポリシーによってブロックされました
>
> *Blocked by your organization's Device Guard policy*

Once you turn off **Smart App Control**, you may need to reset or reinstall Windows to turn it back on.

Read [Microsoft's guidance](https://support.microsoft.com/en-us/windows/security/threat-malware-protection/smart-app-control-frequently-asked-questions) and decide for yourself whether to turn it off.

You can also review the source code and build the executable yourself. For instructions, see [Build and test katago-gaas](development.md#build-and-test-katago-gaas).

## Initial setup

1. If LizzieYzy is open, close it first.
2. In katago-gaas, select **vast.ai** or **RunPod** from **Provider** (サービス:). The default is **vast.ai**.
3. Click the blue gear button, **Run initial setup** (初期設定をする), in the upper right or **Initial setup** (初期設定) at the bottom.

This starts the following 3 setup steps.

**If you use both providers, you must enter an API key for each.** After you finish initial setup for one provider, select the other provider from **Provider** and run initial setup again.

### Step 1 - Enter your API key

An API key is a string of characters that lets katago-gaas rent and stop GPUs using your account.

![Window for entering a RunPod API key](images/screenshot-apikey.png)

1. Click **Open API keys page** (キーのページを開く).
2. Create an API key on the page that opens in your browser.
3. Copy the key you created and paste it into the input field in katago-gaas.
4. Click **OK**.

| Item | vast.ai | RunPod |
|---|---|---|
| Where to create an API key | [Keys page](https://cloud.vast.ai/manage-keys/) | [Settings](https://console.runpod.io/user/settings) → API Keys |
| How katago-gaas checks the key | It retrieves your balance. | It checks that it can retrieve the instance list, GPU list, and balance. |

To restrict the permissions of your RunPod API key, use the following settings.

| Item | Permissions |
|---|---|
| Pods | Read/Write |
| Catalog | Read |
| Billing | Read |

katago-gaas stores each provider's key so that only your Windows account on this PC can decrypt it. Do not share your keys with anyone.

### Step 2 - Let katago-gaas generate an SSH key pair

This step runs automatically.

katago-gaas prepares a private key and a public key to connect to the rented machine. If you already have an SSH key pair, katago-gaas uses it.

| Item | vast.ai | RunPod |
|---|---|---|
| Private key | Stored on your PC. | Stored on your PC. |
| Public key | Registered with your account during initial setup. | Sent when you rent a GPU. You do not need to register it with your account. |

You can use the same SSH key pair for both providers.

### Step 3 - Add KataGo to LizzieYzy

1. katago-gaas looks for the LizzieYzy folder.
2. When you see `LizzieYzy が見つかりました。これを使いますか?` (*LizzieYzy was found. Use this folder?*), check the folder.
3. If katago-gaas cannot find the folder automatically, select the folder containing a file whose name starts with `lizzie-yzy` and ends with `.jar`.
4. Select **Yes** (はい) in the confirmation dialog to add the **KataGo (katago-gaas)** engine.

An engine is a program that LizzieYzy calls to analyze a position.

- If you have already added other engines, you can choose whether to use **KataGo (katago-gaas)** at startup. If you select **No** (いいえ), select the engine from the engine list in LizzieYzy when you want to analyze a game.
- When adding the engine, katago-gaas modifies the LizzieYzy configuration file `config.txt`. If the file already exists, katago-gaas saves a one-time backup of its original contents as `config.txt.katago-gaas.bak`.
- Both providers use the same engine. You do not need to add it again each time you switch providers.

If you already added the engine under its previous name, **KataGo (vast.ai)**, the name changes to **KataGo (katago-gaas)** the next time you click **Start** (起動). The engine command and the default engine selection remain unchanged.

When initial setup is complete, the gear button changes to a right-pointing triangle, **Start**. Initial setup alone does not rent a GPU.
