# Command line

After completing initial setup, you can also use katago-gaas from Command Prompt.

| Command | What it does |
|---|---|
| `katago-gaas.exe` | Opens the main window. |
| `katago-gaas.exe session` | Sets up the GPU and starts LizzieYzy. Stops the GPU when you close LizzieYzy. |
| `katago-gaas.exe start` | Gets the GPU and KataGo ready to use without starting LizzieYzy. |
| `katago-gaas.exe stop` | Stops the GPU and confirms that the instance has stopped. Keeps KataGo and the model. If katago-gaas cannot confirm that the instance has stopped, it tries to destroy the instance to prevent further charges. |
| `katago-gaas.exe destroy [ID ...]` | Destroys only the instances with the specified IDs, including their disks, and confirms that they have been destroyed. If you omit the IDs, it destroys all KataGo instances. |
| `katago-gaas.exe status` | Displays the instance ID, status, and account balance. If you have multiple KataGo instances, it also displays their GPU models. |
| `katago-gaas.exe version` | Displays the version. |

Command names are case-insensitive. `katago-gaas.exe Stop` works the same as `katago-gaas.exe stop`.

Command-line messages use the same [display language](settings.md#display-language) setting as the window.

To check the status, run the following command.

```bat
katago-gaas.exe status
```

**Once setup is complete, `start` exits and leaves the GPU running.** Run `stop` or `destroy` when you finish using the GPU.

Pressing Ctrl+C while `session` or `start` is running interrupts the command and starts cleanup. Wait for cleanup to finish.

After sending a resume request to vast.ai, katago-gaas waits up to 30 seconds for a response even if you press Ctrl+C. This ensures that it does not miss a rejection.

## Specify a provider

katago-gaas saves the provider you select in the window as `SERVICE` in `katago-gaas.ini`. The command line uses the same setting. The default is `vastai`.

| Setting | vast.ai | RunPod |
|---|---|---|
| Configuration file | `SERVICE=vastai` | `SERVICE=runpod` |
| Command Prompt | `set SERVICE=vastai` | `set SERVICE=runpod` |

This example uses an RTX 4090 on RunPod.

```bat
set SERVICE=runpod
set GPU=RTX 4090
katago-gaas.exe status
katago-gaas.exe session
```

To clear the values you set in this Command Prompt window, run the following commands.

```bat
set SERVICE=
set GPU=
```

`stop` and `destroy` apply to KataGo instances on the selected provider. Switching providers leaves instances on the previous provider unchanged. It does not stop or destroy them.

At the end of each command, katago-gaas checks for any remaining KataGo instances on the other provider and displays a warning if it finds any. It skips providers for which you have not set an API key. If you have set an API key but the check fails, katago-gaas displays a message saying it could not complete the check.

If you have used both providers, you can check the status of each as shown below.

```bat
set SERVICE=vastai
katago-gaas.exe status
set SERVICE=runpod
katago-gaas.exe status
set SERVICE=
```

## Switch GPUs

These examples show how to switch from your current RTX 3090 to an RTX 4090 on the command line. For instructions on using the window, see [Switch GPUs](usage.md#switch-gpus).

To specify the GPU model to rent, set `GPU` in the configuration file or as an environment variable to `RTX 3090`, `RTX 4090`, or `RTX 5090`.

### Default behavior without spare instances

While you still have a KataGo instance with an RTX 3090, select an RTX 4090 and start a session.

```bat
set GPU=RTX 4090
katago-gaas.exe session
```

If the existing instance has a different GPU model from the one you selected, the window displays a confirmation dialog asking whether to switch. The `start` and `session` commands cannot ask for confirmation, so they exit with exit code 4 without making any changes.

Here is an excerpt from the output.

```text
[katago-gaas] Instance abcd1234efgh56 uses RTX 3090 (selected GPU: RTX 4090).
[katago-gaas] Nothing changed. To switch GPUs, run "Destroy" and start again. To use the current GPU, switch back to RTX 3090.
```

| Instance status | Status after the command exits |
|---|---|
| Stopped | The instance remains stopped. |
| Running | **The instance keeps running, and GPU charges continue.** Run `katago-gaas.exe stop` when you are not using it. |

If the instance is running, katago-gaas also displays the following warning.

```text
[katago-gaas] [CAUTION] Instance abcd1234efgh56 is still running and GPU charges continue. Run "Stop" when you are done.
```

To switch to an RTX 4090, destroy the current instance and run `start` or `session` again. After destruction, katago-gaas must set up KataGo and the model again.

```bat
katago-gaas.exe destroy
katago-gaas.exe session
```

To cancel the switch and use the RTX 3090, restore the previous `GPU` setting and run the command again.

```bat
set GPU=RTX 3090
katago-gaas.exe session
```

### Switch with spare instances enabled

On either provider, if you [use spare instances](usage.md#use-spare-instances) (`USE_SPARES=1`), a GPU model mismatch does not cause the command to exit with exit code 4. You do not need to destroy the current instance.

This example selects an RTX 4090 and starts a session while you still have an instance with an RTX 3090.

```bat
set USE_SPARES=1
set GPU=RTX 4090
katago-gaas.exe session
```

| RTX 3090 instance status | What happens at startup |
|---|---|
| Stopped | katago-gaas leaves the RTX 3090 stopped and tries to resume an RTX 4090 instance. If you have no RTX 4090 instance, it rents a new one. |
| Running | katago-gaas uses the running RTX 3090 even though you selected an RTX 4090. |

If the provider rejects the resume request for the selected GPU, katago-gaas tries the other stopped instances in order of increasing hourly cost, regardless of GPU model. In this example, it tries the RTX 3090. If you also have an RTX 5090, it tries that as well. If the provider rejects all resume requests, katago-gaas rents a new instance with the selected GPU.

| Provider | What happens to an instance after a rejected resume request |
|---|---|
| vast.ai | katago-gaas destroys the instance before trying the next one. If it cannot confirm that the instance has been destroyed, it exits with exit code 1 without trying to resume another instance or rent a replacement instance. |
| RunPod | katago-gaas leaves the instance stopped. It destroys the old instance only after renting a new instance with the same GPU model and completing setup. |

Here is an excerpt from the output when the instance is running.

```text
[katago-gaas] Running instance abcd1234efgh56 uses RTX 3090 (selected GPU: RTX 4090). To switch GPUs, run "Stop" and start again.
```

To switch to an RTX 4090, run `stop` first, then run `start` or `session` again.

```bat
katago-gaas.exe stop
katago-gaas.exe session
```

## Choose which instances to destroy

Run `status` to check the IDs of the instances you want to destroy. The following excerpt shows 2 stopped instances on RunPod.

```text
[katago-gaas] Instance abcd1234efgh56: Stopped (RTX 4090, no GPU charges, disk charges: $2.00/month)
[katago-gaas] Instance wxyz5678ijkl90: Stopped (RTX 5090, no GPU charges, disk charges: $2.00/month)
```

This example keeps the RTX 4090 and destroys only the RTX 5090.

```bat
katago-gaas.exe destroy wxyz5678ijkl90
```

Separate multiple IDs with spaces. **If you omit the IDs, katago-gaas destroys all KataGo instances on the selected provider.**

| When you specify IDs | What happens |
|---|---|
| A specified ID does not match any KataGo instance | katago-gaas leaves the instance with that ID untouched and exits with exit code 1. If you also specify valid IDs, it destroys those instances. |
| A start or another destroy operation is in progress, preventing you from destroying individual instances | katago-gaas exits with exit code 1 without destroying anything. Wait for the operation to finish and run the command again. |

Here is an excerpt from the message displayed when another operation is in progress.

> Another start or destroy operation is in progress. Cannot destroy individual instances. No instances were destroyed.

If you omit the IDs, katago-gaas cancels any startup process in progress and destroys all KataGo instances.

## Configure settings with environment variables

You can also specify each setting in `katago-gaas.ini` using an environment variable with the same name. Environment variables take precedence over the configuration file.

| Environment variable | Purpose |
|---|---|
| `SERVICE` | Set to `vastai` or `runpod`. |
| `GPU` | Set to `RTX 3090`, `RTX 4090`, or `RTX 5090`. |
| `USE_SPARES` | On either provider, set to `1` to use spare instances or `0` (default) to disable them. |
| `UI_LANG` | Set the display language to `ja` (Japanese) or `en` (English). |
| `KATAGO_GAAS_HOME` | Specifies the home folder used as the base location for SSH files and other files. |
| `KATAGO_GAAS_STATE_DIR` | Specifies the folder for settings, logs, lock files, and other files. |

The following environment variables are specific to each provider.

| Purpose | vast.ai | RunPod |
|---|---|---|
| Specify the API key directly | `VAST_API_KEY` | `RUNPOD_API_KEY` |
| Specify a file containing the API key | `VAST_API_KEY_FILE` | `RUNPOD_API_KEY_FILE` |
| Specify the API endpoint | `VAST_API_BASE` | `RUNPOD_API_BASE` |
| Default API endpoint | `https://console.vast.ai/api` | `https://api.runpod.io` |

katago-gaas looks for each provider's API key in the following order.

| Priority | vast.ai | RunPod |
|---|---|---|
| 1 | `VAST_API_KEY` environment variable | `RUNPOD_API_KEY` environment variable |
| 2 | File specified by `VAST_API_KEY_FILE` | File specified by `RUNPOD_API_KEY_FILE` |
| 3 | `api_key.dat` saved during initial setup | `api_key_runpod.dat` saved during initial setup |
| 4 | `%USERPROFILE%\.config\vastai\vast_api_key` | `%USERPROFILE%\.config\runpod\api_key` |

If a key saved during initial setup exists but katago-gaas cannot decrypt it, katago-gaas does not use a key from another location.

If you specify a key or key file using an environment variable, that setting takes precedence even if you enter the API key again in the window.

For provider-specific defaults, pricing units, and other settings, see [Settings](settings.md).
