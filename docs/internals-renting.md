# How katago-gaas rents a GPU

For new GPU rentals, katago-gaas searches for candidates and sends rental requests to the selected provider.

## Search criteria for new rentals

| Item | vast.ai | RunPod |
|---|---|---|
| Search endpoint | `POST /v0/bundles/` | `GET /v2/catalog/gpus` |
| One candidate per | Rental offer | GPU model |
| Number of GPUs | 1 | 1 |
| Eligible machines | Machines that meet the criteria | Secure Cloud only |
| Maximum hourly GPU rate | `MAX_PRICE` | `MAX_PRICE` |
| Maximum disk rate | `MAX_STORAGE_PRICE` | Unspecified |
| Countries to exclude | `EXCLUDE_COUNTRIES` | Unspecified |
| Minimum disk size retained while stopped | 8 GB | 10 GB |

The default maximum hourly GPU rates are as follows.

| GPU | vast.ai | RunPod |
|---|---:|---:|
| `RTX 3090` (default) | $0.30 | $0.60 |
| `RTX 4090` | $0.60 | $1.00 |
| `RTX 5090` | $0.90 | $1.60 |

For details on these settings in `katago-gaas.ini`, see [Pricing and machine requirements](settings.md#pricing-and-machine-requirements).

### Search criteria for vast.ai

The following table lists the main search criteria sent to `/v0/bundles/` on vast.ai.

| API field | Default criterion | Configurable setting |
|---|---|---|
| `type` | `on-demand` | — |
| `verified` | `true` | — |
| `external` | `false` | — |
| `rentable` | `true` | — |
| `gpu_name` | `RTX 3090` or `RTX 3090 Ti` | `GPU` (`GPU_NAMES` takes precedence if specified) |
| `num_gpus` | 1 | — |
| `reliability` | Greater than 0.99 | — |
| `disk_space` | At least 8 GB | `DISK_GB` (minimum) |
| `allocated_storage` | 8 GB | `DISK_GB` |
| `inet_down` | At least 200 | — |
| `direct_port_count` | At least 1 | — |
| `cuda_max_good` | At least 12.8 | — |
| `cpu_arch` | `amd64` | — |
| `dph_total` | At or below the maximum rate for the GPU | `GPU` (`MAX_PRICE` takes precedence if specified) |
| `storage_cost` | At most $0.25/GB per month | `MAX_STORAGE_PRICE` |
| `geolocation` | Exclude `CN` | `EXCLUDE_COUNTRIES` |

If you set `DISK_GB` to a value below 8, katago-gaas raises it to 8.

### Search criteria for RunPod

katago-gaas sends `GET /v2/catalog/gpus` with `product=POD` and `include=AVAILABILITY` to retrieve the GPU list and GPU availability.

GPUs that meet the following criteria qualify as candidates.

| Item | Criterion |
|---|---|
| GPU name | Matches a name specified by `GPU` or `GPU_NAMES` |
| `secure` | `true` |
| `price.secure` | Greater than 0 and at or below `MAX_PRICE` |
| `availability` | Any value except `NONE` |

For GPU IDs such as `NVIDIA GeForce RTX 4090`, katago-gaas removes the leading `NVIDIA ` and `GeForce ` and matches the result against `RTX 4090`. It also checks the `name` field in the catalog.

You cannot choose the host machine. There is 1 candidate per GPU model.

### How katago-gaas ranks and tries candidates

1. On vast.ai, katago-gaas removes machines listed in `bad_machines.txt` from the search results if their exclusion period is still in effect.
2. It sorts the remaining candidates in order of increasing estimated monthly cost, calculated using the following formula.

    ```text
    Estimated monthly cost
     = Hourly GPU rate × Expected monthly usage in hours
     + Monthly disk rate per GB × Disk size
    ```

    Expected monthly usage in hours (`USAGE_HOURS_PER_MONTH`) defaults to 20 hours.

3. It tries up to the top 3 candidates in order.

For RunPod, katago-gaas uses a rate of $0.20 per GB per month for a volume while the instance is stopped. All candidates have the same disk charges, so katago-gaas tries them in order of increasing hourly GPU rate.

### How katago-gaas handles machines where setup failed

If setup fails on a newly rented vast.ai instance because of a problem on the machine, katago-gaas records the machine ID and timestamp in `bad_machines.txt`.

- For records with a timestamp, katago-gaas excludes the machine from consideration for 14 days from the recorded time.
- For records without a timestamp, katago-gaas excludes the machine from consideration indefinitely.

RunPod candidates have no host machine ID, so katago-gaas does not record or exclude machines.

### Instance rental requests

| Item | vast.ai | RunPod |
|---|---|---|
| API | `PUT /v0/asks/{id}/` | `POST /v2/pods` |
| Default image | `nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04` | `runpod/pytorch:2.8.0-py3.11-cuda12.8.1-cudnn-devel-ubuntu22.04` |
| Startup script | Passed in `onstart`. | Passed in `cmd` as the first command the container runs. |
| SSH public key | Added to the account during initial setup. | Passed in `PUBLIC_KEY` under `env`. |

The following table lists the main fields sent to RunPod.

| Field | Value |
|---|---|
| `name` | `KATAGO_LABEL` |
| `image` | `KATAGO_IMAGE` |
| `gpu.id` | ID of the GPU selected from the catalog |
| `gpu.count` | `1` |
| `cloud` | `SECURE` |
| `disk` | `10` (container disk, in GB) |
| `mounts.persistent.size` | `DISK_GB` (defaults to 10 GB. Values below 10 are raised to 10.) |
| `mounts.persistent.path` | `/workspace` |
| `ports` | `["22/tcp"]` |
| `env.PUBLIC_KEY` | The SSH public key from your PC with the comment `katago-gaas` |
| `cmd` | An array of 3 elements containing `bash`, `-c`, and the startup script followed by `exec /start.sh` |

When the RunPod startup script finishes, execution continues with the image's original `/start.sh`.

### How katago-gaas repeats the search when no GPUs are available on RunPod

If katago-gaas cannot rent any instance on RunPod in either of the following situations, it waits 5 seconds and searches for candidates again.

- The selected GPU is within the maximum rate, but the search reports that none are available (`availability` is `NONE`).
- The search finds a candidate, but RunPod rejects the rental request with HTTP 400. This is the response RunPod returns when no GPUs are available.

katago-gaas repeats the search up to 3 times per startup. The log pane displays `Waiting 5 seconds, then searching again (retry 1 of 3).` Clicking **Stop** during the wait cancels the operation immediately. You cannot change the number of retries or the wait time in the settings.

If katago-gaas still cannot rent an instance after 3 retries, it displays `No GPU matched your rental criteria.` followed by further guidance, or `Setup failed for all candidates.`, and exits.

katago-gaas does not repeat the search in the following situations.

- The rate exceeds the maximum or RunPod does not offer the selected GPU on Secure Cloud.
- RunPod rejects the rental request for a reason other than availability, such as insufficient API key permissions.
- katago-gaas has already rented at least 1 instance, including an instance it destroyed because it was unusable.
- The rental outcome is unknown.

If spare instances are enabled and a stopped instance has not yet been tried, katago-gaas tries to resume that instance instead of repeating the search.

On vast.ai, katago-gaas does not repeat the search. It tries up to 3 candidates in order.

Availability on RunPod can change within seconds. During testing with an RTX 4090 on December 30, 2026, the GPU catalog alternated between reporting no availability and reporting availability at intervals of about 6 seconds. In one case, RunPod rejected a rental request immediately after reporting availability, and a manual retry 12 seconds later succeeded.

In a test on actual hardware, the catalog initially reported no availability, and the first automatic search retry succeeded. Setup took 31 seconds from clicking **Start**. Automatic search retries after a rejected rental request have been verified only in automated tests.

### What happens when a newly rented RunPod instance is slow to start

`swapSlow` in `start.go` performs the following steps in order.

1. It uses `bootedWithin` to wait for the instance to start (until RunPod assigns an SSH endpoint).
2. If the instance still has not started after `SLOW_BOOT_SEC` seconds (15 by default), it keeps the current instance and calls `CreateElsewhere` in `runpod.go` to request a replacement with the same GPU model in another location (data center).
3. If it rents a replacement, it destroys the slow instance and waits for the replacement to start.
4. If the replacement is also slow, it tries to rent a replacement in another location once more. It rents at most 2 replacements per startup. Even if the third instance is slow, it waits up to the limit set by `BOOT_TIMEOUT_SEC`.

If no other location has an available GPU or katago-gaas cannot retrieve the list of locations, it continues waiting for the current instance to start without renting a replacement.

If a communication failure or similar issue leaves the replacement rental outcome unknown, katago-gaas cancels startup and tries to destroy the rented instances to avoid leaving 2 instances behind. As with other [unknown rental outcomes](#how-katago-gaas-handles-unknown-rental-outcomes), it keeps the rental request record.

## How katago-gaas handles unknown rental outcomes

katago-gaas classifies the outcome of a GPU rental request into 3 categories.

| Outcome | vast.ai | RunPod |
|---|---|---|
| Success | HTTP 2xx with `success` set to `true` and a valid `new_contract` in the JSON response | HTTP 2xx with a valid `id` in the JSON response |
| Rejection | HTTP 4xx with a response that parses as a JSON object, or HTTP 2xx with `success` set to `false` | HTTP 4xx with a response that parses as a JSON object |
| Unknown | Communication failure, HTTP 5xx, an unreadable response, a response indicating success but missing an ID, or similar issues | Communication failure, HTTP 5xx, an unreadable response, a missing or invalid ID, or similar issues |

When trying candidates for a new rental, katago-gaas takes the following actions.

| Outcome | Next step |
|---|---|
| Success | Uses the returned ID to check that the instance has started. |
| Rejection | Tries the next candidate if available. On RunPod, also displays a summary of the response. |
| Unknown | Checks the instance list without renting the next candidate. |

### What happens before and after a rental request

- **Before sending the request**, katago-gaas saves the timestamp and candidate ID on the first line of the file listed below. If it keeps existing KataGo instances while renting a new one, it records their IDs on the second line in the format `known abcd1234efgh56,wxyz5678ijkl90`. If it cannot write the record, it does not send the request.
- **After sending the request**, katago-gaas waits for the full response even if it receives an instruction to interrupt the operation.

| vast.ai | RunPod |
|---|---|
| `pending_create.txt` | `pending_create_runpod.txt` |

If the provider rejects a rental request or the outcome is unknown, katago-gaas saves a record of the response in `last_create_error.log`. Both providers share this file.

### How katago-gaas checks whether a rental succeeded

When trying a candidate for a new rental, katago-gaas takes the following steps in order.

1. katago-gaas checks the instance list up to 6 times at intervals of about 10 seconds.
2. If it finds an instance with the target label and an ID missing from `known`, it continues setup on that instance. The outcome remains unknown as long as only instances that existed before the request are visible.
3. If it finds no such instance, it cancels the new rental process.
4. During cleanup, it waits 15 seconds and tries to destroy only instances with the target label that did not exist before the request.

When katago-gaas requests a replacement because a RunPod instance is slow to start, an unknown outcome causes it to cancel startup immediately and proceed to cleanup.

### How long katago-gaas keeps rental request records

| Situation | How katago-gaas handles the rental request record |
|---|---|
| The outcome is known | Deletes the record. |
| katago-gaas exits while the outcome is still unknown | Keeps the record. |

The record has a validity period of 10 minutes. While the record is valid and the rental outcome remains unknown, katago-gaas handles that provider as follows.

- It neither rents a new GPU nor resumes a stopped instance. Even if you disable spare instances, it does not resume instances listed in `known`.
- It does not assume that no charges apply if the list is empty or shows only instances that existed before the request.

If you try to start an instance with spare instances enabled, katago-gaas displays `You cannot start an instance until the rental outcome is confirmed.`

The record expires after 10 minutes. Expiration alone does not confirm that the provider is no longer charging you.
