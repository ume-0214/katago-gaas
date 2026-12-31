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
| Switching providers displays `Initial setup required` | You need to enter an API key for each provider. Click the blue gear button (**Run initial setup**) in the upper-right corner or the blue gear button (**Initial setup**) in the lower-left corner. |
| `Invalid API key format. Paste the key again.` | Copy the API key you created for the selected provider again and paste it. |
| `vast.ai rejected this API key.`<br>or `RunPod rejected this API key.` | Check the selected provider and the API key, then paste the key again. |
| `This API key lacks the required permissions.` | Create a new RunPod API key. To limit permissions, set Pods to Read/Write and both Catalog and Billing to Read. |
| You want to reenter a saved API key | Select the provider and click the blue gear button (**Initial setup**) in the lower left of the window. |
| `Could not connect to vast.ai.`<br>or `Could not connect to RunPod.` | Check your internet connection and run **Initial setup** again. |
| `Your vast.ai account has no funds.`<br>or `Your RunPod account has no funds.` | Add funds on the selected provider's Billing page. |
| `ssh was not found.` | In Windows, go to **Optional features** and add **OpenSSH Client**. |
| `LizzieYzy (lizzie-yzy*.jar) was not found in the selected folder.` | Extract the LizzieYzy download and select the folder containing the `.jar` file. |
| `Could not find Java to start LizzieYzy.` | Use the version of LizzieYzy with Java bundled (`windows64.with.java`). |
| katago-gaas cannot add the engine to LizzieYzy | Close LizzieYzy and run initial setup again. If instructions for adding the engine manually appear, use the command shown there. |
| LizzieYzy opens, but analysis does not start | Wait about 10 seconds for the model to load. Also check that **KataGo (katago-gaas)** is the selected engine. |
| LizzieYzy still shows the old engine name, **KataGo (vast.ai)** | The name changes automatically the next time you click **Start** in katago-gaas. If the name change fails, it does not affect analysis. |
| `Invalid settings prevent analysis from starting.` | Correct the indicated settings in `katago-gaas.ini` and click the teal circular arrow (**Refresh status**) in the lower left of the window. |
| The provider switches back after you change it in the window | Check whether the `SERVICE` environment variable is set. Environment variables take precedence over the configuration file. |
| You cannot select a GPU from **GPU to rent:** | Wait for the operation to finish. If the drop-down list displays **Set in config file**, see [Specify a GPU](settings.md#specify-a-gpu). |
| `An analysis session is already running. Use the existing window.` | Use the copy of katago-gaas you started earlier. |

## What to do if you cannot rent a GPU

When no GPUs are available to rent on RunPod, katago-gaas automatically repeats the search up to 3 times per startup. If the log pane displays `Waiting 5 seconds, then searching again (retry 1 of 3).`, the first retry will begin in 5 seconds. Wait for the search to finish. You can click **Stop** during the wait to cancel immediately.

If you see `No GPU matched your rental criteria.` or `Setup failed for all candidates.`, check the log pane for the reason.

| Item | vast.ai | RunPod |
|---|---|---|
| Maximum rate | Check `MAX_PRICE` and `MAX_STORAGE_PRICE`. | Check `MAX_PRICE`. katago-gaas does not repeat the search if the rate exceeds the maximum. |
| No GPUs are available | Wait a while or select a different GPU. | If the rate is within the maximum, katago-gaas automatically repeats the search. If you still cannot rent a GPU, wait a while or select a different GPU. |
| The provider rejected the rental request | katago-gaas tries the next candidate if one is available. | Check the response in the log pane. If RunPod returns HTTP 400 because no GPUs are available and katago-gaas has not rented any instance, it automatically repeats the search. |

RunPod may not offer the selected GPU on Secure Cloud. In that case, katago-gaas does not repeat the search. katago-gaas does not rent GPUs on Community Cloud.

If spare instances are enabled and a stopped instance has not yet been tried, katago-gaas tries that instance instead of repeating the search.

Before changing the maximum rate, review the [rental criteria](settings.md#pricing-and-machine-requirements) and your budget.

## Resume and setup issues

| Symptom or message | What to do |
|---|---|
| The instance never resumes, so katago-gaas rents a replacement instance every time | On either provider, an instance cannot resume if another user is using its GPU. RunPod often rejects resume requests after an instance has been stopped for a few minutes. katago-gaas automatically rents a replacement, so you do not need to do anything. Check the `Response:` line in the log pane for the reason for the rejection. If you [set up a spare instance with a different GPU](usage.md#use-spare-instances), katago-gaas can try it before renting a replacement instance. Disk charges apply to each instance even while it is stopped. |
| A stopped instance on vast.ai disappeared on its own | Check the log pane to see whether vast.ai rejected a resume request. Rejected requests remain queued. To prevent the instance from starting later and incurring charges, katago-gaas destroys it immediately, regardless of the spare instance setting. |
| `Could not resume the instance. Another user may be using the GPU. Destroying the instance and renting a replacement.` | katago-gaas automatically destroys the instance and rents a replacement instance. Wait for KataGo setup to finish. |
| On RunPod, you see `Insufficient funds to resume the instance. Add funds and start again` | katago-gaas cancels the operation and leaves the instance stopped. Add funds on the [Billing page](https://console.runpod.io/user/billing) and click **Start** again. |
| `Startup has taken at least 15 seconds. Renting a replacement in another location.` | A newly rented RunPod instance is slow to start. katago-gaas keeps the current instance while it tries to rent a replacement with the same GPU model in another location (data center). Check the following log entries. |
| `Rented a replacement (EU-CZ-1). Destroying slow instance abcd1234efgh56.` | katago-gaas rented a replacement in another location. It destroys the slow instance and continues setup on the replacement. You pay for both instances for a few seconds. |
| `Could not rent a replacement in another location. Continuing to wait for startup.` | No other location had an available GPU, or katago-gaas could not retrieve the list of locations. Wait for the current instance to start. |
| `Replacement rental outcome unknown. Canceling.` | katago-gaas cancels startup and tries to destroy the rented instances to avoid leaving 2 instances behind. Follow the instructions in the log pane and check the [RunPod console](https://console.runpod.io/pods) for any remaining instances. |
| `Could not connect over SSH.` | Check the following log entries for the results of the replacement rental or cleanup. If you generated a new SSH key pair, destroy the old instance before starting. |
| `The automatic stop watchdog is not running.` | katago-gaas cancels setup. Check the result of the stop or destroy operation. |

## Check instance status and billing

| Symptom or message | What to do |
|---|---|
| The window reports multiple stopped instances | To keep them as spare instances, select the **Use a spare with another GPU if resume fails** checkbox. To keep only 1 instance, click [**Destroy**](usage.md#destroy-instances), clear the checkbox for the 1 instance you want to keep, and click **Destroy selected**. |
| `Could not retrieve status` | Check your internet connection and click the teal circular arrow (**Refresh status**) in the lower left of the window. |
| `Rental outcome not yet confirmed` | Wait a few minutes and click **Refresh status**. Follow the instructions in the log pane to click **Stop**, then check the console as well. |
| A caution says that an instance on the other provider has not stopped | Switch to that provider and click **Stop** or **Destroy**. |
| A caution says that a stopped instance remains on the other provider | Disk charges apply. If you no longer need the instance, switch to that provider and click **Destroy**. |
| A caution about the other provider says `Could not check whether any instances remain` | katago-gaas cannot read that provider's API key or connect to the provider. If you also rent GPUs from that provider, check the instances in its console. |
| `[WARNING] Could not confirm that all instances stopped. Charges may continue.` | **Click Destroy or open the console of the provider you used and confirm that the instance has stopped or been destroyed.** |
| `[WARNING] Could not confirm the destruction. Charges may continue.` | **Open the console of the provider you used and check whether any instances remain.** |

If you used both providers, check both consoles.
