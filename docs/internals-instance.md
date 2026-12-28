# KataGo setup and the watchdog

This page describes how a rented instance sets up KataGo and how the watchdog automatically stops an idle instance.

## How the instance sets up KataGo

Both providers use the same setup script, `remote/remote_setup.sh`. If `flock` is available, the script uses it to prevent multiple copies from running at the same time.

On both vast.ai and RunPod, a newly rented instance starts downloading KataGo and the model at startup without waiting for an SSH connection. It then performs a test run.

| Item | Details |
|---|---|
| KataGo | v1.19.0 |
| Release build | `cuda12.8-cudnn9.8.0`, Linux x64 |
| Package format | AppImage. The instance extracts and runs it inside the container. |
| Model source | [Networks page on katagotraining.org](https://katagotraining.org/networks/) |
| Model selection | Each new instance downloads the current `Strongest confidently-rated network`. |
| Model at the time of testing | `kata1-tf3-b11c768-s12502M-d6619M` (11 blocks, 768 channels) |
| `numSearchThreads` | `16` |
| `nnMaxBatchSize` | `8` |
| `numNNServerThreadsPerModel` | `2` |

KataGo uses the same settings for all GPU models. For a comparison of analysis speeds across GPUs, see [Rates and performance measurements](billing.md#rates-and-performance-measurements).

## Main files on the instance

On both providers, KataGo runs from `/root/katago`.

| Item | vast.ai | RunPod |
|---|---|---|
| Storage location for KataGo and the model | `/root/katago` | `/workspace/katago` |
| `/root/katago` | Directory | Symbolic link to `/workspace/katago` |
| What happens when the instance stops | The disk is retained. | `/workspace` is retained, and the container disk is deleted. |

The following are the main files used to set up and run KataGo.

| Path | Contents |
|---|---|
| `/root/katago/katago` | Downloaded KataGo executable |
| `/root/katago/squashfs-root/` | Directory containing the extracted AppImage |
| `/root/katago/model.bin.gz` | Trained model |
| `/root/katago/model_name.txt` | File name of the downloaded model |
| `/root/katago/gtp.cfg` | KataGo settings for GTP |
| `/root/katago/gtp.sh` | Script that sets the CUDA library paths and other options, then starts KataGo |
| `/root/katago/.katago-gaas-verified` | Setup marker indicating that setup and functional testing are complete |
| `/root/watchdog.sh` | Automatic stop watchdog |
| `/root/watchdog.log` | Watchdog activity log |

On RunPod, the instance also stores SSH host keys in `/workspace`.

| Path | Contents |
|---|---|
| `/workspace/.katago-gaas/hostkeys/` | SSH host keys retained when the instance stops |
| `/etc/ssh/` | Directory where the instance restores host keys at startup |

On the first startup, the instance generates its own host keys and saves them in `/workspace/.katago-gaas/hostkeys/`. On resume, it restores the saved keys to `/etc/ssh/`.

## How katago-gaas speeds up setup when an instance resumes

### Setup on a new instance

Your PC writes the SSH endpoint to `katago_gaas.conf`.

On both providers, the instance writes a marker to `.katago-gaas-verified` after setup and the test run succeed. Your PC normally uses a single SSH connection to wait for setup to finish and checks the marker and watchdog [the same way it does on resume](#what-katago-gaas-checks-when-an-instance-resumes).

On vast.ai, the startup script may start running after SSH connections become available. Your PC waits up to 20 seconds per connection, including any time before setup begins. If setup is still in progress, your PC reconnects and continues waiting.

If setup or the test run fails at startup, or if setup never starts, your PC connects over SSH and performs the following steps.

1. Runs `remote_setup.sh` to set up KataGo and the model.
2. Sends `name` and `quit` to `gtp.sh` and checks that KataGo responds and exits normally.
3. Checks that the watchdog is running and that the configured values at startup have been recorded.
4. Writes the marker to `.katago-gaas-verified`.

In both cases, the marker consists of the first 8 bytes of the setup script's SHA-256 hash in hexadecimal.

### How katago-gaas checks the RunPod SSH endpoint

On RunPod, the IP address or public port of the SSH endpoint changes each time an instance resumes.

The instance list does not include the SSH endpoint, so katago-gaas retrieves `ssh.direct.host` and `ssh.direct.port` with `GET /v2/pods/{id}`.

For the first 2–3 seconds after an instance resumes, the API may return the previous endpoint and uptime. katago-gaas checks the endpoint as follows.

1. It reads `startedAt` and `runtime.uptime` from the response for the individual instance.
2. It subtracts `startedAt` from the time in the response's `Date` header to calculate the elapsed time in seconds since the current startup.
3. If `runtime.uptime` exceeds the elapsed time by more than 5 seconds, it treats the endpoint as the previous one and retrieves it again.
4. If the SSH connection fails, it also retrieves the individual instance again.
5. If the endpoint has changed, it rewrites `katago_gaas.conf` and tries to connect.

### How your PC stores SSH host keys

Your PC stores SSH host key records separately for each provider.

| Item | vast.ai | RunPod |
|---|---|---|
| File name for `UserKnownHostsFile` | `known_hosts_katago_gaas` | `known_hosts_katago_gaas_runpod` |
| `HostKeyAlias` (spare instances disabled) | Unspecified. Records keys by endpoint. | `katago-gaas-<ID>` |
| `HostKeyAlias` (spare instances enabled) | `katago-gaas-<ID>` | `katago-gaas-<ID>` |

With spare instances enabled, your PC records host keys by instance ID for both providers. When you rent a new instance, it removes only records for instances that no longer exist.

With spare instances disabled, your PC recreates the host key records for that provider when you rent a new instance.

On RunPod, your PC can check the host key against the record for the same instance even when the endpoint changes each time the instance resumes.

### What katago-gaas checks when an instance resumes

On resume, katago-gaas checks the following conditions over SSH.

- The setup marker matches the current setup script.
- `gtp.sh` is executable.
- `model.bin.gz` exists and is not empty.
- The watchdog is running.

| Check result | Action |
|---|---|
| All conditions are met | Skips the setup script and the KataGo test run. |
| The marker is missing, the setup script has changed, or a required file is missing | Repeats setup and the test run. |
| Setup is complete, but katago-gaas cannot confirm that the watchdog is running | Checks again several times and cancels setup if it still cannot confirm that the watchdog is running. |

On RunPod, repeating setup and the test run because the setup marker did not match took about 30 seconds. The next resume took about 10 seconds.

### The engine command in LizzieYzy

The engine name for both providers is **KataGo (katago-gaas)**.

With the default file locations, the command has the following form.

```text
C:\Windows\System32\OpenSSH\ssh.exe -F <user-folder>\.ssh\katago_gaas.conf katago-gaas /root/katago/gtp.sh
```

The actual command uses the full path to the user folder and encloses paths containing spaces in quotation marks.

The command stays the same when you switch providers. The startup process updates the endpoint in `katago_gaas.conf`.

If the katago-gaas engine is still registered under its old name, **KataGo (vast.ai)**, katago-gaas updates only the name at the start of the next analysis session. It leaves the command, the default engine selection, and all other engine entries unchanged.

## How the watchdog works

### Watchdog settings at startup

| Item | vast.ai | RunPod |
|---|---|---|
| Startup script | `remote/remote_onstart.sh` | `remote/remote_boot_runpod.sh` |
| How it runs | vast.ai runs `onstart` when the instance starts. | Runs as the first command in the container. |

When renting a new instance, katago-gaas replaces `IDLE_LIMIT_MIN` and `MAX_HOURS` in the script with their configured values. For both providers, it appends `remote/remote_boot_prep.sh` to the startup script. If the setup marker is missing, this part of the script starts KataGo setup and a test run in the background.

vast.ai limits `onstart` to 4048 characters. katago-gaas removes comment lines, compresses the script with gzip, and encodes it in base64 before sending it. If the result still exceeds the limit, katago-gaas omits the part that starts setup early and sends only the watchdog. It sends the startup script to RunPod as is.

When an instance resumes, a new watchdog starts with the values set when the instance was first rented.

The RunPod startup script also performs the following steps at every startup.

1. Makes `/workspace/katago` accessible through `/root/katago`.
2. Generates SSH host keys or restores the saved keys.
3. Starts the watchdog.
4. If the marker indicating that setup and functional testing are complete is missing, starts KataGo setup and a test run in the background.
5. Passes control to the image's original `/start.sh`.

### When the watchdog triggers an automatic stop

The watchdog performs the following steps every 60 seconds.

1. If `MAX_HOURS` hours have elapsed since startup, it begins the automatic stop procedure.
2. It retrieves GPU utilization with `nvidia-smi`.
3. If GPU utilization is 5% or higher, it resets the idle time counter to 0.
4. If GPU utilization is below 5%, it increments the counter by 1.
5. If the counter reaches `IDLE_LIMIT_MIN`, it begins the automatic stop procedure.

If the watchdog cannot retrieve GPU utilization, it treats it as 0%.

### How the watchdog stops the instance

For an automatic stop, the watchdog uses the ID and API key available on the instance.

| Item | vast.ai | RunPod |
|---|---|---|
| Instance ID | `CONTAINER_ID` | `RUNPOD_POD_ID` |
| Instance API key | `CONTAINER_API_KEY` | `RUNPOD_API_KEY` |
| Stop request | `PUT /v0/instances/{id}/` | `POST /v2/pods/{id}/action` |
| Stop request body | `{"state":"stopped"}` | `{"action":"stop"}` |
| Successful stop request | HTTP 200 with `success` set to `true` | HTTP 200 |
| Destroy request | `DELETE /v0/instances/{id}/` | `DELETE /v2/pods/{id}` |
| Successful destroy request | HTTP 200 with `success` set to `true` | HTTP 204 |

The `RUNPOD_API_KEY` on a RunPod instance is specific to that instance. It is separate from the account API key you can set in the environment variable of the same name on your PC.

You do not need to pass the API key stored on your PC to the instance.

If the watchdog is still running after sending a stop request, it repeats the procedure at 30-second intervals. Starting with the 10th attempt, it also tries to destroy the instance.
