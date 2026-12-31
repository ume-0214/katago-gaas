# Costs and billing risks

## Costs and startup times

### When charges apply

An instance is a runtime environment with a GPU and a disk. The RunPod console calls it a Pod.

| Instance status | vast.ai | RunPod |
|---|---|---|
| Running | Hourly GPU rate plus disk charges | Hourly GPU rate plus storage charges |
| Stopped | Disk charges only | Volume charges only |
| After destruction | $0 | $0 |

vast.ai also applies data transfer charges. Rates vary by machine.

When you stop the GPU, KataGo and the model remain available for your next session.

| Item | vast.ai | RunPod |
|---|---|---|
| What remains while stopped | The disk on the rented machine | The `/workspace` volume |
| Default size | 8 GB | 10 GB |
| Cost while stopped | Varies by machine. | $0.20 per GB per month. A 10 GB volume costs $2.00 per month. |

RunPod deletes the container disk every time you stop the instance.

If you keep spare instances, both providers charge you for each stopped instance.

| Example disk charges while stopped | vast.ai (8 GB per instance) | RunPod (10 GB per instance) |
|---|---|---|
| 1 instance | One machine cost $0.11 per month and another cost $1.60 per month. | $2.00 per month |
| 2 instances | $1.71 per month for these 2 machines | $4.00 per month ($6.00 per month for 3 instances) |

**Disk charges continue while the instance is stopped. To stop all charges, click Destroy.** If you have multiple instances, leave them all selected when you destroy them.

### Maximum rates for new rentals

The maximum rate is a search criterion for new rentals. It does not limit your total spending.

The default maximum hourly GPU rates are as follows.

| GPU | vast.ai | RunPod |
|---|---:|---:|
| RTX 3090 | $0.30 | $0.60 |
| RTX 4090 | $0.60 | $1.00 |
| RTX 5090 | $0.90 | $1.60 |

If you set `MAX_PRICE` in the [configuration file](settings.md#pricing-and-machine-requirements), that value takes precedence for both providers. It does not apply when you resume a stopped instance.

| Item | vast.ai | RunPod |
|---|---|---|
| Maximum disk rate | $0.25 per GB per month by default | No maximum rate setting. |
| Cost while stopped at the default disk size | Up to $2.00 per month | $2.00 per month |

Only vast.ai lets you change the maximum disk rate with `MAX_STORAGE_PRICE`.

### Check actual rates

Rates vary by machine and over time. Check the following places for current rates. The examples show an RTX 4090 on RunPod.

| When | Where to look | What you see and an example |
|---|---|---|
| When renting an instance | Log pane | GPU charges and disk charges while stopped<br>`Renting: RTX 4090  $0.890/h  Secure Cloud  (disk charges while stopped: $2.00/month)` |
| While analyzing | Below the status at the top of the window | The GPU model in use and its hourly rate (if available)<br>`Elapsed time 0:08 · RTX 4090 $0.890/h` |
| While stopped | Below the status at the top of the window | Monthly disk charges and balance<br>`RTX 4090 · Disk $2.00/month · Balance $9.72` |

To calculate disk charges for a stopped RunPod instance, multiply the volume size in GB by $0.20 per GB per month.

### How long startup takes

These estimates cover the time from when you click **Start** until LizzieYzy opens.

| Startup operation | vast.ai | RunPod |
|---|---:|---:|
| Rent a new instance | About 1–5 minutes | About 20 seconds to 1 minute |
| Successfully resume a stopped instance | Within 1 minute | About 10–20 seconds |
| The provider rejects the resume request because no GPUs are available, and katago-gaas immediately destroys the instance and rents a replacement | Not measured on actual hardware | About 20–30 seconds, including destruction and rental of the replacement (about 50 seconds if slow startup requires another replacement in a different location) |

When you rent a new instance on RunPod, the log pane displays `Waiting for instance … to start (takes about 20 seconds to 1 minute)`.

On RunPod, instance startup (until RunPod assigns an SSH endpoint) usually takes a few seconds. In rare cases, it takes 2 minutes or more.

If startup takes at least 15 seconds (the default value of `SLOW_BOOT_SEC`), katago-gaas keeps the current instance and tries to rent a replacement with the same GPU model in another location (data center). If it succeeds, it destroys the slow instance and continues setup on the replacement. **Both instances run for a few seconds at the same time, and you pay for both during that time.**

If no other location has an available GPU or katago-gaas cannot retrieve the list of locations, it continues waiting for the current instance to start. It rents at most 2 replacements per startup. Even if the third instance is slow, katago-gaas waits up to the limit set by `BOOT_TIMEOUT_SEC`.

When katago-gaas had to set up KataGo again on resume on RunPod, it took about 30 seconds to confirm startup.

After LizzieYzy opens, KataGo takes about another 10 seconds to load the model.

Startup time for a new rental depends on whether the machine already has the template for the runtime environment (the container image).

Startup takes longer if setup fails on one candidate machine and katago-gaas tries the next candidate.

See [Measured startup times](#measured-startup-times) for actual measurements.

### Why the same GPU may be unavailable next time

Stopping an instance does not reserve its GPU. Both providers immediately reject the resume request if another user is using that GPU.

On RunPod, after an instance has been stopped for a few minutes, resume requests are often rejected because another user is using the GPU on the same host. katago-gaas automatically rents a replacement, so you do not need to do anything.

| When the provider rejects a resume request because no GPUs are available | vast.ai | RunPod |
|---|---|---|
| Without spare instances (default) | katago-gaas destroys the instance without waiting for startup, confirms that it has been destroyed, and rents a new instance. | katago-gaas destroys the instance without waiting for startup, confirms that it has been destroyed, and rents a new instance. |
| With spare instances | katago-gaas destroys the instance immediately. It confirms that the instance has been destroyed before trying the next candidate. | katago-gaas leaves the instance stopped and tries the next candidate. It destroys the old instance only after it rents a replacement with the same GPU model and completes setup. |

On vast.ai, even when the provider rejects a resume request, the instance stays stopped and the resume request remains queued.
**If you leave the instance in place, it starts automatically when the GPU becomes available, and GPU charges begin.** In a test on actual hardware, the instance started about 6 and a half minutes after the rejection.

No method for canceling a queued request has been confirmed. For this reason, katago-gaas destroys any instance whose resume request vast.ai rejects, regardless of the spare instance setting.

- If katago-gaas cannot confirm that the instance has been destroyed, it does not resume another spare instance or rent a replacement. It tries to destroy the instance again during cleanup.
- If the provider accepts the resume request but the instance does not enter the running state, katago-gaas waits up to 120 seconds by default (`RESUME_TIMEOUT_SEC`). If it cannot confirm startup, it destroys the instance and proceeds to resume a spare instance or rent a replacement.

With either provider, you can [resume a spare instance with a different GPU](usage.md#use-spare-instances) before renting a replacement. Its cost and analysis speed may differ from those of the GPU you selected.

When you rent a replacement instance, katago-gaas sets up KataGo and the model from scratch.

If RunPod rejects a resume request because of insufficient funds, katago-gaas keeps the stopped instance and does not rent a replacement. Add funds on the [Billing page](https://console.runpod.io/user/billing), then click **Start** again.

## How to avoid ongoing charges

### How your PC confirms that the GPU has stopped

When LizzieYzy exits, katago-gaas takes the following steps in order.

1. It asks the selected provider to stop the GPU.
2. It retrieves the instance list to confirm that the instance has stopped.
3. If it cannot confirm that all instances have stopped, it retrieves the list again and tries to destroy only the instances that have not stopped, including their disks. It keeps the instances it has confirmed are stopped.

katago-gaas also performs cleanup if setup fails or you interrupt the process.

### How the watchdog helps if your PC fails

In case your PC suddenly stops working, katago-gaas also runs a program on the rented machine to stop the instance automatically. This program is called the watchdog.

By default, the watchdog on the rented machine asks the provider to stop its own instance when either of the following conditions is met.

- GPU utilization has been very low for 30 minutes.
- 6 hours have passed since the instance started.

The instance is subject to an automatic stop if you leave LizzieYzy open without using the GPU. It is also subject to an automatic stop 6 hours after startup, even during analysis.

If the instance keeps running despite repeated stop requests, the watchdog also tries to destroy it.

### When the GPU may keep running

katago-gaas may be unable to confirm that an instance has stopped or been destroyed in the following situations.

- You lose your internet connection.
- katago-gaas cannot connect to your provider.
- Your PC loses power.
- You force katago-gaas to exit in Task Manager.
- The watchdog stops working.

| Item | vast.ai | RunPod |
|---|---|---|
| Watchdog testing | Startup, configured values, and automatic stops were verified. | Automatic stops were verified. |
| Button for checking status (purple square with an outward-pointing arrow in the lower left) | **vast.ai console** | **RunPod console** |
| Instance list | [vast.ai console](https://console.vast.ai/instances/) | [RunPod console](https://console.runpod.io/pods) |

**If katago-gaas cannot confirm that an instance has stopped or been destroyed, charges may continue. Open the console for the provider you used and check the instance status.**

### What to do if the rental outcome is unknown

If you lose your connection immediately after sending a GPU rental request, your PC may be unable to determine the outcome even if the provider has rented you an instance.

To prevent 2 instances from running at the same time, katago-gaas does not rent a new instance or resume a stopped instance on the same provider while it waits for confirmation.

If you see `Rental outcome not yet confirmed`, follow these steps to check the outcome.

1. Under **Provider:**, select the provider you used for the rental request.
2. Wait a few minutes, then click the teal circular arrow (**Refresh status**) in the lower left of the window.
3. Use the wait time shown in the log pane as a guide, then click **Stop** again.
4. Also check the instance list in that provider's console.

**An instance may appear later even if the list is empty when you first check it.**

### Which instances katago-gaas manages

katago-gaas identifies KataGo instances by the name (label) assigned to each instance. The default label is `katago`.

**Stop** applies to all instances with the same label on the selected provider. If you have multiple instances, [**Destroy**](usage.md#destroy-instances) lets you choose which ones to destroy. Charges continue for any instances you keep.

- **If you switch providers**, katago-gaas does not stop or destroy instances on the previous provider. If any remain, it [displays a caution in the log pane](usage.md#choose-a-provider).
- **If you rent an instance for another purpose**, do not give it the same label.
- **If you use multiple PCs**, do not use katago-gaas on multiple PCs at the same time to manage instances with the same provider, account, and label. The mechanism that prevents you from starting a second copy works only within a single PC. You could stop or destroy an instance that another PC is using.

**katago-gaas cannot stop charges for instances used for purposes other than KataGo.**

## Rates and performance measurements

The following measurements show costs and analysis speeds on the dates indicated. They do not reflect current costs or analysis speeds.

### GPU rates and analysis speed

#### vast.ai on December 26, 2026

- All GPU rates are in dollars per hour.
- Analysis speed was measured with `katago benchmark` using the `kata1-tf3-b11c768` model.
- All GPUs used 16 search threads.

| GPU | Rate at rental | Lowest / median rate at search time | Analysis speed |
|---|---:|---:|---:|
| RTX 3090 | 0.179 | 0.16 / 0.27 | About 1,080–1,110 visits per second |
| RTX 4090 | 0.401 | 0.41 / 0.50 | About 2,460–2,820 visits per second |
| RTX 5090 | 0.562 | 0.49 / 0.74 | About 3,050–3,230 visits per second |

Disk charges for 8 GB ranged from $0.50 to $1.60 per month, depending on the rented machine.

#### RunPod on December 27, 2026

These rates were checked on Secure Cloud.

| GPU | Hourly rate | What was checked |
|---|---:|---|
| RTX 3090 | $0.50 | No GPUs were available at the time of the check. |
| RTX 4090 | $0.89 | An instance was rented and tested. |
| RTX 5090 | $1.39 | The rate was checked. |

Volume charges while stopped were $0.20 per GB per month. A 10 GB volume cost $2.00 per month.

### Measured startup times

**RunPod (December 27 and 30, 2026)**

On December 30, resume requests were tested at different intervals after stopping an RTX 4090 instance on Secure Cloud. After a rejection, the test repeated the resume request every 30 seconds.

| Time from stop to resume request | Result |
|---|---|
| 30 seconds | The instance resumed and started in 3 seconds. |
| 2 minutes | RunPod rejected the request. It accepted 1 request 2 and a half minutes after the rejection. |
| 4 minutes | RunPod rejected the request. It also rejected all 6 requests over the next 3 minutes. |

Every rejection returned HTTP 400 with the message `There are not enough free GPUs on the host machine to start this pod.`

In regular use on December 27 and 30, the interval between stopping an instance and the next startup was 4–60 minutes. RunPod rejected all 11 resume requests for an RTX 4090 on Secure Cloud. In 10 cases, katago-gaas automatically rented a replacement and finished setup. Measured from clicking **Start**, 8 of them took 19–45 seconds. The other 2 hit a slow machine and took 52 seconds (with a replacement rented in another location) and 2 minutes 40 seconds (waiting for the same instance to start). In the remaining case, RunPod also rejected the rental request because no GPUs were available, and clicking **Start** again succeeded.

Of 6 rentals made after a rejected resume request, 5 had startup wait times of 3–7 seconds and 1 had a startup wait time of 140 seconds. The instance with the 140-second wait took 2 minutes and 40 seconds to become ready.

For 4 consecutive rentals on December 30, startup wait times were 2–6 seconds.

**vast.ai (December 27, 2026)**

These measurements are for new RTX 3090 rentals.

| Version | Run | Startup wait time | Time from startup to ready | Total |
|---|---:|---:|---:|---:|
| 3.1.2 | 1 | 30 seconds | 11 seconds | 42 seconds |
| 3.1.2 | 2 | 42 seconds | 12 seconds | 55 seconds |
| 3.1.2 | 3 | 59 seconds | 6 seconds | 67 seconds |
| 3.1.1 | 1 | 73 seconds | 26 seconds | 100 seconds |
| 3.1.1 | 2 | 162 seconds | 28 seconds | 191 seconds |

In 3.1.2, resuming a stopped instance took 20 seconds and 46 seconds (2 runs). Stop and destroy operations were also verified.

**vast.ai (December 26, 2026)**

| Operation | Time taken |
|---|---:|
| Rent a new instance and complete setup | About 66 seconds to 5 minutes |
| Successfully resume a stopped instance | 16–46 seconds |
| Rent a replacement after a failed resume | 3–5 minutes |

When a resume succeeded on vast.ai, most of the time was spent waiting for vast.ai to start the instance.

**RunPod (December 27, 2026)**

These measurements were taken on Secure Cloud with spare instances enabled in 3.2.0. They cover the time from running the `start` command until `Ready` appeared.

| Operation in 3.2.0 | Time taken |
|---|---:|
| Rent a new RTX 4090 instance | 23.6 seconds |
| Leave the RTX 4090 stopped and rent a new RTX 5090 instance | 31.4 seconds |
| Resume the stopped RTX 5090 after RunPod rejects the RTX 4090 resume request | 9.5 seconds |
| Resume the stopped RTX 4090 after RunPod rejects the RTX 5090 resume request | 7.9 seconds |
| Resume the selected RTX 4090 (leave the RTX 5090 stopped) | 9.0 seconds |
| Rent a new RTX 4090 instance after RunPod rejects both resume requests | 30.4 seconds, 22.5 seconds |

In the last 2 runs, katago-gaas destroyed the RTX 4090 instance whose resume request was rejected after the new instance was ready. It left the RTX 5090 stopped.

The following measurements were taken on a Secure Cloud RTX 4090 in 3.1.2 and earlier versions.

In 3.1.2, a new instance was ready in 34 seconds. Renting a replacement after a failed resume took a total of 21 seconds and 28 seconds (2 runs). A successful resume could not be tested because no GPUs were available at the time.

| Operation | 3.1.1 | 3.1.0 |
|---|---:|---:|
| Rent a new instance and complete setup | 15–70 seconds (10 runs) | 28–98 seconds (6 runs, 5 of them within 40 seconds) |
| Successfully resume a stopped instance | 7–9 seconds (3 runs) | About 7 seconds (2 runs) |
| Rent a replacement after a failed resume | 20 seconds and 26 seconds total (2 runs) | 34–45 seconds total (4 runs) |
| Stop | About 6 seconds | About 6 seconds |
| Destroy | About 5 seconds | About 5 seconds |

- In 3.1.1, most new instances were ready in 15–20 seconds. Other recorded times were 25 seconds, 42 seconds, and 70 seconds. The reason for the 70-second startup is unknown.
- In 3.1.0, new rentals on the same day took 30 seconds and 45 seconds. All 3 previously recorded replacement rentals took 34–35 seconds, including destruction.
- Of 11 resume attempts across 3.1.0 and 3.1.1, 6 succeeded. RunPod rejected the remaining 5 resume requests, and katago-gaas automatically destroyed the instances and rented replacements.
- In 3.1.0, KataGo responded in 9 seconds after the engine command configured in LizzieYzy was run.
- In 3.1.0, with the watchdog wait time set to 1 minute, the instance stopped automatically about 80 seconds after startup.

**vast.ai (December 28, 2026)**

These measurements cover the time from running the `start` command until `Ready` appeared.

| Spare instance setting | Operation | Time taken |
|---|---|---:|
| On | Rent a new RTX 3090 instance | 83.5 seconds |
| On | Leave the RTX 3090 stopped and rent a new RTX 4090 instance | 121.5 seconds |
| On | Leave the spare RTX 4090 instance stopped and resume the selected RTX 3090 | 13.0 seconds |
| Off | Resume the RTX 3090 | 33.2 seconds |

For the RTX 4090, katago-gaas could not rent the first candidate but successfully rented the second.
