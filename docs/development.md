# Build instructions and test coverage

## Build and test katago-gaas

Use Go 1.27 or later.

You can build the executable for 64-bit Windows on Linux, WSL, or macOS.

```bash
./build.sh
```

The script performs the following steps in order.

1. `go vet .`
2. `GOOS=windows GOARCH=amd64 go vet ./...`
3. `go test . -count=1`
4. Build the executable for 64-bit Windows.

The output file is `dist/katago-gaas.exe`.

To run only the tests, use the following command.

```bash
go test . -count=1
```

To also regenerate the resource file that embeds the icon and Windows manifest, use the following command.

```bash
./build.sh --res
```

This also requires Python 3 and the build tool `github.com/akavel/rsrc@v0.10.2`.

### Main source files

| File | Purpose |
|---|---|
| `main.go` | Command handling, logging, and interrupt handling |
| `service.go` | Provider-specific defaults, endpoints, supported operations, and a common interface for API calls |
| `config.go` | Configuration file handling, defaults, and reading and writing API keys |
| `lang.go` | Display language selection and message translation |
| `lang_en.go` | Table of Japanese messages and their English translations |
| `api.go` | Communication with the vast.ai API and HTTP handling shared by both providers |
| `runpod.go` | Communication with the RunPod REST API v2, retrieval of status and SSH endpoints, and requests to rent a replacement in another location |
| `ops.go` | Instance lists, confirmation of stop and destroy operations, locking, and records of requests with unconfirmed outcomes |
| `start.go` | Machine selection, startup, replacement rentals for slow startup, resume, SSH connections, and KataGo setup |
| `stop.go` | Stop and destroy operations and status display |
| `others.go` | Checks for remaining instances on the other provider and displays warnings |
| `session.go` | LizzieYzy startup, renaming engines that use the previous name, and cleanup after LizzieYzy exits |
| `setup.go` | API key validation, SSH key pair setup, public key registration with vast.ai, and LizzieYzy configuration |
| `gui_windows.go` | Windows user interface |
| `gui_icons_windows.go` | Button icons and tooltips that appear when you hover over them |
| `sys_windows.go` | Windows file locking, process control, and API key encryption |
| `remote/remote_setup.sh` | KataGo setup on the instance |
| `remote/remote_onstart.sh` | Watchdog configuration and startup when a vast.ai instance starts |
| `remote/remote_boot_runpod.sh` | `/workspace` setup, SSH host key storage and restoration, and watchdog configuration and startup when a RunPod instance starts |
| `remote/remote_boot_prep.sh` | Appended to both providers' startup scripts to begin KataGo setup and the test run early |
| `runpod_test.go` | Mock RunPod API and tests for API calls |
| `runpod_flow_test.go` | Tests for startup, resume, stop, destroy, settings, and other RunPod operations |
| `rentretry_test.go` | Tests for repeating the search when no GPUs are available to rent and displaying the response to a rejected resume request |
| `slowboot_test.go` | Tests for replacement rentals and cleanup when a RunPod instance is slow to start |
| `spares_test.go` | Tests for startup with spare instances enabled, destruction by ID, and rental request records |
| `spares_vast_test.go` | Tests for rejected resume requests and the use of spare instances on vast.ai |
| `lang_test.go` | Tests for display language selection and the translation table |
| `lang_flow_test.go` | Tests for operations with the display language set to English |
| `build.sh` | Checks, tests, and the Windows executable build |

### Add or change messages

- Write messages in Japanese in the source code. To display a message in English, katago-gaas uses the Japanese text as the key to look up the translation in the `enText` table in `lang_en.go`.
- katago-gaas automatically translates format strings passed to `say`, `Say`, or `bad` when it displays the message.
- Pass all other Japanese text through `tr`, `trf`, `errf`, or `msgErr`.
- When you add or change a message, update the corresponding translation in `lang_en.go`.
- `lang_test.go` reports Japanese strings that bypass the translation functions, missing or extra entries in the translation table, and mismatched format specifiers such as `%s`.
- `lang_flow_test.go` tests startup, stop, destroy, initial setup, and command execution with the display language set to English.

## What has been tested

When features are added or changed, they undergo functional testing on rented GPUs.
Other behavior is covered by automated tests using mock APIs and SSH. Run `./build.sh` to run the automated tests.

### Test environment

| Item | Details |
|---|---|
| OS | Windows 11 (64-bit) |
| Display scaling | 100% |
| LizzieYzy | 2.5.3 (windows64 version with bundled Java) |
| vast.ai GPUs | RTX 3090 / RTX 4090 / RTX 5090 |
| RunPod cloud type | Secure Cloud |
| RunPod GPUs | RTX 4090 / RTX 5090 |

### Operations tested on rented GPUs

In the tables, “Untested” means the operation has not been tested on actual hardware from that provider.

For setup and stop times, see [measurements](billing.md#measured-startup-times).

| Initial setup | vast.ai | RunPod |
|---|---|---|
| Open the API key input dialog | Tested | Tested |
| Enter an API key again after entering an incorrect key | Tested | Untested |
| Save the API key | Tested | Untested |
| Generate an SSH key pair and register the public key | Tested | Untested |

Most operations that involve starting and closing LizzieYzy were tested with a program that stands in for LizzieYzy. The following table shows how far testing went with LizzieYzy itself and how KataGo responses were verified.

| LizzieYzy and KataGo | vast.ai | RunPod |
|---|---|---|
| Start LizzieYzy itself | Tested up to the point where **KataGo (vast.ai)** appeared in the engine list | Tested up to the point where clicking **Start** opened LizzieYzy |
| Get a response from KataGo using the engine command added to LizzieYzy | Tested using a stand-in program that splits the command the same way LizzieYzy does | Tested by running the command directly |

| Start, stop, and destroy | vast.ai | RunPod |
|---|---|---|
| Rent a new instance and complete setup | Tested | Tested |
| Automatically repeat the search and rent an instance after the initial search reports no available GPUs | Not applicable | Tested (the first retry succeeded, and setup took 31 seconds from clicking **Start**) |
| Simulate slow startup and rent up to 2 replacements, each on a different machine in another location (data center) | Not applicable | Tested |
| Complete setup on a replacement and verify that no instances remain after exit | Not applicable | Tested with a test executable that treats the first instance as slow to start |
| Encounter a genuinely slow machine and rent a replacement after waiting 15 seconds | Not applicable | Tested twice in regular use. In both cases, setup finished on a replacement in another location. |
| Resume a stopped instance | Tested | Tested |
| Verify that the SSH host key fingerprint stays the same after resume | Untested | Tested |
| Automatically destroy the instance and rent a replacement instance if the instance cannot resume | Tested when katago-gaas waits for startup before renting a replacement instance. Renting a replacement immediately after a rejected resume request is untested. | Tested, including renting a replacement immediately after a rejected resume request |
| Click **Stop** to stop the instance | Tested during analysis | Tested |
| Close the katago-gaas window during analysis and verify that the instance stops and katago-gaas exits automatically | Tested | Untested |
| Click **Destroy** to destroy the instance | Tested | Tested |

Replacement rentals under simulated slow startup conditions were tested on actual RunPod hardware on December 30, 2026. On the same day, 2 instances in regular use had still not started after 15 seconds, and katago-gaas rented replacements in another location.

During testing with an RTX 4090 on RunPod on December 30, the GPU catalog alternated between reporting no availability and reporting availability at intervals of about 6 seconds. In one case, RunPod rejected a rental request immediately after reporting availability, and a manual retry 12 seconds later succeeded. The automatic search retry after the catalog reported no availability was tested on actual hardware.

On the same day, an RTX 4090 instance on Secure Cloud resumed 30 seconds after it was stopped and started in 3 seconds. RunPod rejected resume requests after 2 minutes and 4 minutes. The test repeated each rejected request every 30 seconds. In the 2-minute case, RunPod accepted 1 request 2 and a half minutes after the rejection. In the 4-minute case, it rejected all 6 requests over the next 3 minutes. Every rejection returned HTTP 400 and reported that the host did not have enough free GPUs.

In regular use on December 27 and 30, the interval between stopping an instance and the next startup was 4–60 minutes. RunPod rejected all 11 resume requests. In 10 cases, katago-gaas automatically rented a replacement and finished setup. In the remaining case, RunPod also rejected the rental request because no GPUs were available, and clicking **Start** again succeeded. The timings are recorded in [Costs and billing risks](billing.md).

| Switching GPUs or providers | vast.ai | RunPod |
|---|---|---|
| Select the GPU to rent in the window | Tested | Tested |
| Select **Yes** and **No** in the confirmation dialog for switching GPUs | Tested by switching between RTX 3090 / RTX 4090 / RTX 5090 | Untested |
| Verify that the window displays **Set in config file** when `GPU_NAMES` is set | Tested | Untested |
| Switch providers in the window | Untested | Tested |
| Verify that a warning appears if instances remain on the previous provider | Untested | Tested |

| Using spare instances | vast.ai | RunPod |
|---|---|---|
| Save the **Use a spare with another GPU if resume fails** setting | Tested the checkbox display, saving the setting, and the 3 lines in the log pane | Tested |
| Display the status of multiple instances in the window | Untested | Tested |
| Leave the RTX 4090 stopped and click **Start** to rent a new instance with an RTX 5090 | Untested | Tested (no confirmation dialog appeared for the switch) |
| Display the GPU model and cost during analysis | Untested | Tested with an RTX 5090 and a stand-in for LizzieYzy |
| Resume the selected GPU when a spare instance is available | Tested (`start` resumed the RTX 3090 and left the RTX 4090 stopped) | Tested with an RTX 4090 |
| Resume a spare instance when the provider rejects the resume request for the selected GPU | Untested | Tested with both the RTX 4090 and the RTX 5090 selected in turn |
| Rent a new instance with the selected GPU when the provider rejects both resume requests | Untested | Tested (after setup of the new RTX 4090 finished, katago-gaas destroyed only the old RTX 4090 and kept the RTX 5090) |

On vast.ai, running `start` with spare instances enabled rented a new instance with an RTX 3090. After stopping it, the test rented a new instance with an RTX 4090 while keeping the RTX 3090. The `status` command displayed the GPU models for both instances.

In a separate test, vast.ai rejected resume requests twice. Another user started using the GPU within 2 minutes of the instance stopping in one case and about 5 minutes later in the other. This situation cannot be reproduced on demand.

| Choosing which instances to destroy | vast.ai | RunPod |
|---|---|---|
| Destroy only the instances selected in the **Destroy instances** window | Untested | Tested |
| Leave all instances selected and verify that katago-gaas destroys all of them | Untested | Tested |
| Verify that a confirmation dialog with **Yes** and **No** appears when there is only 1 instance | Untested | Tested |
| Specify IDs with `destroy` and destroy only the selected instances | Tested (katago-gaas destroyed only the RTX 4090 and kept the RTX 3090) | Tested |
| Specify an ID with `destroy` that does not match any KataGo instance and verify that nothing is destroyed | Untested | Tested |

| Command line | vast.ai | RunPod |
|---|---|---|
| Check the status with `status` | Tested | Tested |
| Start an analysis session with `session` | Tested | Untested |
| Rent a new instance with `start` | Tested | Tested |
| Resume a stopped instance with `start` | Tested | Tested |
| Stop an instance with `stop` | Tested | Tested |
| Destroy an instance with `destroy` | Tested | Tested |

| Watchdog | vast.ai | RunPod |
|---|---|---|
| Check watchdog startup and configured values on the instance | Tested | Untested |
| Verify that the watchdog automatically stops the instance after approximately the configured wait time | Tested | Tested |

The following operations work the same way on both providers, so they are listed together. All have been tested on actual hardware.

- Automatically detect the LizzieYzy folder
- Select the LizzieYzy folder when automatic detection fails
- Add an engine to LizzieYzy
- Change only the name of an engine previously added as **KataGo (vast.ai)** to **KataGo (katago-gaas)**
- Prevent starting a second copy of katago-gaas
- Use katago-gaas when the home folder path contains spaces and Japanese characters

The following display language behavior was tested on actual hardware using RunPod and the Japanese edition of Windows 11.

- If `UI_LANG` is unspecified, the window opens in Japanese.
- Selecting **English** from the drop-down list switches the entire window to English and saves `UI_LANG=en` in the configuration file.
- The next time the window opens, it uses the language saved in the configuration file.
- The display stays in English through startup with a new rental, analysis, stop, and destruction.
- The language drop-down list is disabled while an operation is in progress.
- Command-line messages appear in English with `UI_LANG=en` and in Japanese when `UI_LANG` is unspecified.

### Behavior tested only with mock APIs

The following behavior has not been tested on actual hardware.

- Cleanup starts when you press Ctrl+C while `session` is running.
- A destroy operation with specified IDs overlaps with another operation.
- The outcome of a GPU rental request is unknown.
- katago-gaas finds a candidate on RunPod and automatically repeats the search when RunPod rejects the rental request with HTTP 400 because no GPUs are available.
- The outcome of a replacement rental for a slow RunPod instance is unknown.
- After renting a replacement on RunPod, katago-gaas cannot confirm that the slow instance has been destroyed.
- When vast.ai rejects a resume request for a spare instance, katago-gaas destroys that instance and resumes the next spare instance.
- When vast.ai rejects a resume request, katago-gaas destroys the instance and rents a replacement instance without waiting for startup.
- Clicking **Start** in the window starts an instance on vast.ai with spare instances enabled.
- The **Destroy instances** window destroys instances on vast.ai.

### What remains untested

| Item | What remains untested |
|---|---|
| Analysis in LizzieYzy itself | Selecting an engine from the engine list and displaying analysis results remain untested on both providers. |
| RTX 3090 on RunPod | No RTX 3090 GPUs were available in Secure Cloud at the time of testing. |
| RunPod response when a resume request is rejected due to insufficient funds | Untested on actual hardware. Handling of HTTP 402 is based on the official documentation. |
| Keyboard controls in **Destroy instances** | Using Tab / Enter is untested. |
| Default language on the English edition of Windows | Whether katago-gaas displays messages in English when `UI_LANG` is unspecified remains untested on actual hardware. |
| Display scaling other than 100% | Window appearance and operation, including the **Destroy instances** window, are untested. |
| Windows sign-out and shutdown | katago-gaas implements the stop request and cleanup handoff, but whether the instance stops remains untested. |
| Forced termination in Task Manager | Whether the instance stops after forced termination remains untested. In this case, only the watchdog on the instance can stop it automatically. |
