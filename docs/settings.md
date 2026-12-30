# Settings

To change settings, open the following file in Notepad or another text editor.

```text
%LOCALAPPDATA%\katago-gaas\katago-gaas.ini
```

To open the settings folder, paste `%LOCALAPPDATA%\katago-gaas` into the File Explorer address bar.

- If the configuration file does not exist, create a file named `katago-gaas.ini`.
- Enter only the settings you want to change.
- Keep any lines saved during initial setup.

## Example settings

This example uses an RTX 4090 on RunPod and stops the instance after 20 minutes of GPU inactivity.

```ini
SERVICE=runpod
GPU=RTX 4090
IDLE_LIMIT_MIN=20
```

This example sets the maximum hourly GPU rate on vast.ai to $0.25.

```ini
SERVICE=vastai
MAX_PRICE=0.25
```

After saving the file, click the teal circular arrow (**Refresh status**) in the lower left of the katago-gaas window.

| Situation | How the maximum rate applies |
|---|---|
| Searching for a machine for a new rental | Used as a search criterion. |
| Resuming an existing instance | Does not apply. |

If you lower the maximum rate and want to rent a replacement instance at the new rate limit, destroy the current instance before you start.

## Specify a provider

| Item | vast.ai | RunPod |
|---|---|---|
| Setting | `SERVICE=vastai` | `SERVICE=runpod` |
| Display in the window | **vast.ai** | **RunPod** |

The default value of `SERVICE` is `vastai`. When you select a provider under **Provider:** in the window, katago-gaas saves your selection in the configuration file.

On RunPod, katago-gaas uses only Secure Cloud.

Both providers share the same configuration file.

- Values you specify for settings such as `GPU` and `IDLE_LIMIT_MIN` remain in effect when you switch providers.
- If you leave `MAX_PRICE`, `DISK_GB`, or `KATAGO_IMAGE` unspecified, katago-gaas uses the selected provider's default value for that setting.
- katago-gaas saves API keys in a separate file for each provider.

Switching providers does not stop or destroy instances on the previous provider.

## Pricing and machine requirements

| Setting | vast.ai default | RunPod default | Description |
|---|---|---|---|
| `GPU` | `RTX 3090` | `RTX 3090` | GPU model to rent |
| `USE_SPARES` | `0` | `0` | Whether to use a spare instance with a different GPU if the selected instance cannot resume |
| `MAX_PRICE` | Varies by GPU model. | Varies by GPU model. | Maximum hourly GPU rate in dollars |
| `MAX_STORAGE_PRICE` | `0.25` | Not used in searches. | Maximum disk rate in dollars per GB per month |
| `DISK_GB` | `8` | `10` | Size of the disk that remains after the instance stops (GB) |
| `GPU_NAMES` | Names based on the GPU selection | Names based on the GPU selection | GPU models to search for. Separate multiple names with commas. |
| `EXCLUDE_COUNTRIES` | `CN` | Not used in searches. | Country codes to exclude from consideration. Separate multiple codes with commas. |
| `USAGE_HOURS_PER_MONTH` | `20` | `20` | Expected monthly usage in hours, used to compare the costs of candidates |

### Specify a GPU

When you [choose a GPU](usage.md#choose-a-gpu) under **GPU to rent:** in the window, katago-gaas saves your selection as a setting such as `GPU=RTX 4090`.

| `GPU` value | GPU names to search for |
|---|---|
| `RTX 3090` | `RTX 3090`, `RTX 3090 Ti` |
| `RTX 4090` | `RTX 4090` |
| `RTX 5090` | `RTX 5090` |

If you set `GPU_NAMES`, katago-gaas searches for the names you specify. The drop-down list displays **Set in config file** and no longer lets you select a GPU.

To enable GPU selection in the window again, follow these steps.

1. Delete the `GPU_NAMES` line and save the file.
2. Click **Refresh status**.

If you also set the `GPU_NAMES` environment variable, remove it as well.

### Configure spare instances

When you select the **Use a spare with another GPU if resume fails** checkbox, katago-gaas saves `USE_SPARES=1` in `katago-gaas.ini`. Both providers share this setting.

| Setting | Equivalent values |
|---|---|
| `USE_SPARES=1` (enabled) | `on`, `true`, `yes` |
| `USE_SPARES=0` (disabled, default) | `off`, `false`, `no` |

If you set the `USE_SPARES` environment variable, it takes precedence.

For instructions on setting up a spare instance and information about costs, see [Use spare instances](usage.md#use-spare-instances).

### Set the maximum hourly GPU rate

The default value of `MAX_PRICE` depends on the provider and GPU model. Rates are in dollars per hour.

| `GPU` | vast.ai | RunPod |
|---|---:|---:|
| `RTX 3090` | `0.30` | `0.60` |
| `RTX 4090` | `0.60` | `1.00` |
| `RTX 5090` | `0.90` | `1.60` |

| `MAX_PRICE` | Maximum rate used |
|---|---|
| Specified | katago-gaas uses the specified value even if you switch providers or GPUs. |
| Unspecified | katago-gaas uses the maximum rate based on `SERVICE` and `GPU`, even if you specify `GPU_NAMES`. |

For example, if you set `MAX_PRICE=0.60`, the maximum rate remains $0.60 per hour even if you switch to RunPod.

To restore the default rates for each provider, delete the `MAX_PRICE` line.

### Set disk size and expected usage

| Item | vast.ai | RunPod |
|---|---|---|
| What `DISK_GB` sets | Disk size on the rented machine | Size of the `/workspace` volume |
| Minimum size | 8 GB | 10 GB |
| If you specify a value below the minimum | katago-gaas raises it to 8 GB. | katago-gaas raises it to 10 GB. |
| Cost while stopped | Depends on the machine's rate. | $0.20 per GB per month. |

On RunPod, katago-gaas allocates a 10 GB container disk in addition to the volume. `DISK_GB` does not change the size of this disk. RunPod deletes the container disk every time you stop the instance.

KataGo and the model actually use about 0.5 GB. In December 2026, specifying 4 GB on vast.ai resulted in an allocation of 8 GB and charges for 8 GB.

`USAGE_HOURS_PER_MONTH` helps determine which candidate to try first. Reaching this number of hours does not stop usage.

- On vast.ai, katago-gaas compares the estimated monthly cost of GPU and disk charges combined.
- On RunPod, all candidates have the same volume rate, so changing the expected usage does not change their order of increasing cost.

For details, see [Search criteria for new rentals](internals-renting.md#search-criteria-for-new-rentals).

## Configure automatic stops and timeouts

Both providers share these settings except for `SLOW_BOOT_SEC`.

| Setting | Default value | Description |
|---|---|---|
| `IDLE_LIMIT_MIN` | `30` | Minutes of very low GPU utilization before an automatic stop |
| `MAX_HOURS` | `6` | Maximum time in hours from startup to an automatic stop |
| `BOOT_TIMEOUT_SEC` | `420` | Maximum time in seconds to wait for startup, including startup of a newly rented instance |
| `SLOW_BOOT_SEC` | `0` on vast.ai, `15` on RunPod | Seconds to wait for a newly rented instance to start before trying to rent a replacement with the same GPU model in another location (data center) |
| `RESUME_TIMEOUT_SEC` | `120` | Maximum time in seconds to wait for an instance to enter the running state after the provider accepts a resume request |

katago-gaas configures the 2 automatic stop settings when you rent a new instance. When you resume a stopped instance, it continues to use the settings from the time of rental.

To apply changes, destroy the current instance and rent a new one.

The startup timeout does not include the time needed to connect over SSH or set up KataGo.

- On RunPod, setting `SLOW_BOOT_SEC` to `0` or to a value greater than or equal to `BOOT_TIMEOUT_SEC` disables replacement rentals for slow startup.
- On vast.ai, katago-gaas ignores `SLOW_BOOT_SEC` even if you specify a value.
- If the provider rejects a resume request because no GPUs are available, katago-gaas skips the `RESUME_TIMEOUT_SEC` wait on either provider. On vast.ai, it destroys the instance immediately, regardless of the spare instance setting.
- If the provider accepts the resume request but the instance does not enter the running state, katago-gaas waits up to 120 seconds by default. If it cannot confirm startup, it destroys the instance and proceeds to resume a spare instance or rent a replacement.

## Display language

| Setting | Default value | Description |
|---|---|---|
| `UI_LANG` | Unspecified | Language for messages in the window and on the command line. Use `ja` for Japanese or `en` for English. |

If you leave this setting unspecified, katago-gaas uses Japanese if the Windows display language is Japanese. Otherwise, it uses English.

When you select **日本語** or **English** from the drop-down list at the bottom of the window, katago-gaas saves `UI_LANG=ja` or `UI_LANG=en`, respectively, in `katago-gaas.ini`.

If you set the `UI_LANG` environment variable, it takes precedence over the configuration file. Selecting another language from the drop-down list has no effect. In English, the log pane displays `Could not change the display language. The UI_LANG environment variable takes precedence if set.`

As with other settings, katago-gaas treats any value other than `ja` or `en` as a configuration error. For example, if you enter `UI_LANG=fr`, the English message reads `UI_LANG must be ja or en. Current value: fr`.

Windows supplies the **Yes** and **No** buttons in confirmation dialogs, so they always use the Windows display language.

## Folders and connection endpoints

You can usually keep the settings from initial setup.

| Setting | Default value | Description |
|---|---|---|
| `LIZZIE_DIR` | `%USERPROFILE%\LizzieYzy\2023-06-15-windows64` | LizzieYzy folder. If you select a different folder during initial setup, katago-gaas saves that location. |
| `SSH_EXE` | `C:\Windows\System32\OpenSSH\ssh.exe` | Location of the SSH client |
| `SSH_KEY` | `%USERPROFILE%\.ssh\vast_ed25519` | Location of the SSH private key. Both providers use the same key. |
| `KATAGO_LABEL` | `katago` | Label used to identify KataGo instances |

The container image and API endpoint differ by provider.

| Item | vast.ai | RunPod |
|---|---|---|
| Default `KATAGO_IMAGE` | `nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04` | `runpod/pytorch:2.8.0-py3.11-cuda12.8.1-cudnn-devel-ubuntu22.04` |
| API endpoint setting | `VAST_API_BASE` | `RUNPOD_API_BASE` |
| Default API endpoint | `https://console.vast.ai/api` | `https://api.runpod.io` |

In the table, `%USERPROFILE%` represents your Windows user folder. When specifying a folder or file location in the configuration file, enter the actual full path.

If you specify `KATAGO_IMAGE`, katago-gaas uses that image even when you switch providers. To use each provider's default image, leave this setting unspecified.

`VAST_API_BASE` and `RUNPOD_API_BASE` specify where katago-gaas sends your API keys. Normally, leave these settings unchanged.

- `VAST_API_BASE` accepts `https://` endpoints on `vast.ai` or its subdomains.
- `RUNPOD_API_BASE` accepts `https://` endpoints on `runpod.io` or its subdomains.
- Both settings accept `http://` endpoints on your own PC for testing.

**If you change `KATAGO_LABEL` while instances still exist, you will no longer be able to stop or destroy those instances from katago-gaas.** Before changing the label, destroy all instances with the current label on each provider you have used.

## Configuration file format

- Enter one setting per line in the format `NAME=value`.
- katago-gaas skips blank lines and lines that start with `#` or `;`.
- For rates, use standard ASCII digits and a decimal point, as in `0.25`.
- For sizes and times, use positive integers with 1–6 digits. `SLOW_BOOT_SEC` also accepts `0`.
- katago-gaas uses the default value for any setting that is missing or has an empty value.
- Save the file in UTF-8 encoding (the default in Notepad).
- If an environment variable has the same name as a setting, the environment variable takes precedence.

To specify API keys, use initial setup or [environment variables](cli.md#configure-settings-with-environment-variables).

Invalid settings prevent analysis from starting. When stopping or destroying instances or checking their status, katago-gaas substitutes default values for invalid settings and continues.

If the `SERVICE` value is invalid, katago-gaas selects vast.ai for stop, destroy, and status checks. Check which provider you are about to use.
