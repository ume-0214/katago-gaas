# Architecture and workflow

katago-gaas uses only the Go standard library. It uses the Windows API for windows and file locking.

## System diagram

```mermaid
flowchart TB
    subgraph PC["Your Windows PC"]
        KV["katago-gaas.exe"]
        LZ["LizzieYzy"]
        SSH["OpenSSH"]
    end

    subgraph SERVICE["Selected provider"]
        API["vast.ai API<br>or RunPod REST API v2"]
        subgraph INSTANCE["Rented instance"]
            WD["Watchdog"]
            BOOT["vast.ai or RunPod startup script"]
            KG["KataGo and model"]
        end
    end

    OTHER["Other provider's API"]
    SRC["Download sources<br>GitHub<br>katagotraining.org"]

    KV -->|Starts LizzieYzy and waits for it to exit| LZ
    KV -->|Checks setup and sets up and tests KataGo if needed| SSH
    BOOT -->|Starts| WD
    BOOT -->|Runs setup and a test run if the marker is missing| KG
    LZ -->|GTP| SSH
    KV -->|"HTTPS<br>Rent, stop, destroy"| API
    KV -.->|"HTTPS<br>Check for remaining instances"| OTHER
    SSH -->|SSH| KG
    WD -->|Requests an automatic stop| API
    KG -.->|"Downloads during setup<br>KataGo executable and model"| SRC
```

The `SERVICE` setting determines which API katago-gaas uses to list, search for, start, stop, and destroy instances.

| Item | vast.ai | RunPod |
|---|---|---|
| `SERVICE` | `vastai` | `runpod` |
| API base URL | `https://console.vast.ai/api` | `https://api.runpod.io` |
| List instances | `GET /v1/instances/` | `GET /v2/pods` |
| Retrieve an individual instance | `GET /v0/instances/{id}/` | `GET /v2/pods/{id}` |
| Field that identifies KataGo instances | `label` | `name` |

katago-gaas also checks the other provider when you check the status in the window and at the end of each command.

| Status of the other provider | What katago-gaas displays |
|---|---|
| No API key is configured | Skips the check and displays nothing. |
| An instance with the same label remains | Displays a caution message. The wording depends on whether the instance is running or stopped. |
| An API key is configured, but katago-gaas cannot read the key or retrieve the instance list | Reports that it could not check the status. |

katago-gaas sends no stop or destroy requests to the other provider.

LizzieYzy and KataGo communicate using GTP (Go Text Protocol), a protocol for communicating with Go engines. SSH relays GTP input and output.

## How an analysis session works

1. katago-gaas uses `.session.lock` to prevent a second analysis session from starting.
2. It checks the LizzieYzy engine settings and launcher. It updates the engine name if the old name is still in use.
3. It checks that the SSH client and private key exist.
4. It acquires `.start.lock` to prevent concurrent startup processes.
5. It retrieves the instance list from the selected provider and looks for instances with a matching label.
6. It prepares an instance and checks KataGo and the watchdog over SSH.
7. It starts LizzieYzy and waits for it to exit.
8. After LizzieYzy exits or the session is interrupted, it requests a GPU stop and checks the result.

Both providers share `.session.lock`, `.start.lock`, and `.cancel`, which signals a cancellation.

### How katago-gaas handles existing instances

The following table describes what happens when spare instances are disabled.

If exactly 1 instance has a matching label, katago-gaas checks whether its GPU name is among the names in the search criteria before resuming or using it. If the GPU name is unknown, katago-gaas does not assume the GPU model differs.

| Status | Action |
|---|---|
| Different GPU model | Asks whether to [switch GPUs](usage.md#switch-gpus). |
| Stopped | Sends a resume request. |
| Running or starting | Uses that instance. |
| Stopping | Waits up to 90 seconds for the instance to stop, then checks the GPU model. |
| Unusable | Confirms that the instance has been destroyed, then rents a new instance. |
| Multiple instances with the same label | Cancels the startup process. |
| No matching instances | Looks for candidates for a new rental. |

katago-gaas interprets RunPod statuses as follows.

| RunPod `status` | How katago-gaas interprets it |
|---|---|
| `PROVISIONING`, `STARTING` | Starting |
| `RUNNING` | Running |
| `EXITED` | Stopped |
| `ERROR` | Unusable |
| `TERMINATED` | Destroyed. Excluded from the instance list. |

### How katago-gaas chooses an instance when spares are enabled

When `USE_SPARES=1`, `runSpares` in `start.go` handles instances with the same label in the following order for both providers.

1. If more than 1 instance has not stopped, it cancels the startup process. If only 1 has not stopped and it is running or starting, it uses that instance regardless of the GPU model. If the instance is stopping, it waits up to 90 seconds.
2. If a record of an [unknown rental outcome](internals-renting.md#how-katago-gaas-handles-unknown-rental-outcomes) is still valid, it cancels startup at this point.
3. If an instance with the selected GPU is stopped, it calls `resumeSpare` to try to resume it. If the provider rejects the resume request, it tries instances with other GPU models. If none can resume, it calls `rentNew` to rent a new instance with the selected GPU.
4. If there is no instance with the selected GPU yet, it tries to rent a new instance first. It tries to resume instances with other GPU models only if there are no candidates or setup fails for every candidate.
5. On RunPod, once setup finishes on a new instance, it destroys only those instances whose resume requests were rejected and whose GPU model matches the newly rented GPU.

katago-gaas tries the other GPU models in order of increasing hourly GPU rate. It tries instances with unknown rates last.

Once 1 instance is ready, katago-gaas starts no other instances. It also stops trying candidates if it cancels startup because of insufficient funds or a problem on your PC.

On vast.ai, `resumeSpare` immediately destroys the instance each time the provider rejects a resume request. If it cannot confirm that the instance has been destroyed, it returns exit code 1 without trying to resume the next spare instance or rent a replacement instance.

On RunPod, when the provider rejects a resume request, katago-gaas checks the status of that instance with `GET /v2/pods/{id}`.

| Result of retrieving the individual instance | Action |
|---|---|
| Stopped | Keeps the instance as is. |
| No longer exists | Excludes the instance from consideration for resume. |
| Any other result, or retrieval failed | Requests a stop and checks the result. If it cannot confirm that the instance has stopped, it cancels startup and tries to stop the instance again during cleanup. If it still cannot confirm that the instance has stopped, it tries to destroy it. |

### How providers handle resume requests

| Item | vast.ai | RunPod |
|---|---|---|
| Resume request | `PUT /v0/instances/{id}/` with `{"state":"running"}` | `POST /v2/pods/{id}/action` with `{"action":"start"}` |
| Startup timeout after the provider accepts the resume request | 120 seconds by default | 120 seconds by default |
| Resume request rejected because no GPUs are available | Checks the response body even for HTTP 200. Destroys the instance without waiting for startup. | If the provider rejects the request with HTTP 400, proceeds to the next step without waiting for startup. |

The response to a rejected resume request on vast.ai included the following fields.

```json
{
  "success": false,
  "error": "resources_unavailable",
  "msg": "Required resources are currently unavailable, state change queued."
}
```

`startQueued` in `api.go` treats the resume request as rejected if `success` is `false` and `error` is `resources_unavailable`. `SetState` returns an error that wraps `errStartRefused`.

The instance status remains stopped, but the request remains queued. When a GPU becomes available, the instance starts automatically and charges begin. No way to cancel the queued request has been confirmed.

| On vast.ai with spare instances disabled | Action |
|---|---|
| The provider rejects the resume request | Destroys the instance immediately. Confirms that the instance has been destroyed, then rents a new instance. |
| The provider accepts the resume request, but the instance never reaches the running status | Waits for the time specified by `RESUME_TIMEOUT_SEC`. If it cannot confirm startup, it destroys the instance and rents a replacement instance. |
| katago-gaas cannot confirm that the instance has been destroyed | Returns exit code 1 without renting a new instance. If the provider rejected the resume request, katago-gaas tries to destroy the instance again during cleanup. |

On RunPod, even on Secure Cloud, resume requests are often rejected after an instance has been stopped for a few minutes because another user is using the GPU on the same host. By default, katago-gaas automatically rents a replacement, so you do not need to do anything.

katago-gaas handles responses to RunPod resume requests as follows.

| Response | Action |
|---|---|
| HTTP 2xx | Checks that the instance has started and verifies the SSH endpoint. |
| HTTP 400 | By default, confirms that the instance has been destroyed and rents a new instance. With spare instances enabled, confirms that the instance has stopped, keeps it, and tries the next candidate. |
| HTTP 402 | Treats the response as insufficient funds. Confirms that the instance has stopped and prompts you to add funds without renting a replacement instance. |
| Communication failure or similar issue | Waits for startup and checks the result because the provider may have accepted the request. |

When RunPod rejects a resume request with HTTP 400, katago-gaas displays the response in the log pane and writes it to the log file. The following example shows the response when the host had no free GPUs.

```text
  Response: HTTP 400 title="Bad Request" detail="There are not enough free GPUs on the host machine to start this pod." status=400
```

This line appears immediately before `Could not resume the instance. Another user may be using the GPU. Destroying the instance and renting a replacement.` With spare instances enabled, it appears immediately before `Resume request rejected because another user is using the GPU. Keeping this instance stopped.` This line does not appear on vast.ai.

When katago-gaas rents a replacement instance, it repeats setup from the beginning, starting with KataGo and the model.

### What happens when GPU models differ

The following confirmation applies when spare instances are disabled.

| Response to the switch confirmation | Action |
|---|---|
| **Yes** | Confirms that the existing instance has been destroyed, then rents a new instance. |
| **No** | Makes no changes and returns exit code 4. |
| The command cannot prompt for confirmation | Makes no changes and returns exit code 4. |

After you select **Yes**, katago-gaas checks the instance list twice.

- **Before destruction**, it checks whether the instance changed while waiting for confirmation. If it did, katago-gaas makes no changes and returns exit code 4.
- **After confirming that the instance has been destroyed**, it checks for other instances with the same label. If it finds any, it does not rent a new instance.

If the startup process returns exit code 4, the analysis session also ends without stopping or destroying any instances.

If you select **No** or the command cannot prompt for confirmation, any running instance keeps running. The log indicates that charges continue.

### What happens when setup fails

katago-gaas treats an SSH connection failure as a problem on the machine.

| Type of failure | Action |
|---|---|
| katago-gaas identifies a problem on your PC, such as being unable to write the SSH configuration file | Cancels startup without renting a replacement instance. |
| A newly rented RunPod instance is slow to start | Waits 15 seconds by default, then keeps the current instance while trying to [rent a replacement with the same GPU model in another location (data center)](internals-renting.md#what-happens-when-a-newly-rented-runpod-instance-is-slow-to-start). Destroys the slow instance if the rental succeeds. Continues waiting if no other location has an available GPU or the list of locations cannot be retrieved. |
| The outcome of a replacement rental for a slow RunPod instance is unknown | Cancels startup and tries to destroy the rented instances to avoid leaving 2 instances behind. Keeps the rental request record. |
| Cannot connect over SSH to a resumed instance | Confirms that the instance has been destroyed, then tries the next candidate if spare instances are enabled. Otherwise, rents a new instance. |
| Cannot connect over SSH to a newly rented instance | Confirms that the instance has been destroyed, then tries the next candidate if available. |
| Cannot connect over SSH to an instance that was already running | Cancels startup without renting a replacement instance. |

### What happens when startup is interrupted

On vast.ai, even if you click **Stop** or press Ctrl+C to interrupt startup after a resume request, `requestStart` waits for the full response (up to 30 seconds). This ensures that it detects a rejected resume request.

| Instance prepared during the current startup process | Action |
|---|---|
| Newly rented instance still in setup | Tries to destroy it. |
| Instance whose resume request vast.ai rejected | Tries to destroy it even if it is stopped. |
| Newly rented RunPod instance whose setup finished before an interruption while destroying an older instance with the same GPU model | Tries to stop the newly rented instance. If it cannot confirm that the instance has stopped, it tries to destroy it. |
| Resumed instance | Tries to stop it. If it cannot confirm that the instance has stopped, it tries to destroy it. |
