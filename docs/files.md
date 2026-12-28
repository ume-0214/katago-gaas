# File locations and uninstallation

## Settings and logs

By default, katago-gaas saves these files in the following folder.

```text
%LOCALAPPDATA%\katago-gaas
```

Both providers share the following files.

| File name | Contents |
|---|---|
| `katago-gaas.ini` | Settings such as the selected provider, GPU, and display language |
| `katago-gaas.log` | Activity log |
| `katago-gaas.log.old` | Previous activity log |
| `last_create_error.log` | Record of responses to failed GPU rental requests and similar errors |
| `.start.lock` | Prevents multiple GPU startup processes from running at the same time |
| `.session.lock` | Prevents multiple analysis sessions from running at the same time |
| `.cancel` | Signals the startup process to cancel |

katago-gaas keeps the following files separate for each provider.

| Contents | vast.ai | RunPod |
|---|---|---|
| API key encrypted using a Windows feature | `api_key.dat` | `api_key_runpod.dat` |
| Record of a GPU rental request whose outcome has not been confirmed | `pending_create.txt` | `pending_create_runpod.txt` |
| Record of machines temporarily excluded from consideration after setup failed | `bad_machines.txt` | No file created. |
| Record that the SSH public key was registered with the account | `ssh_key_registered.txt` | No file created. |

RunPod does not let you choose the host machine, so katago-gaas keeps no record of machines where setup failed.

katago-gaas writes each entry in `katago-gaas.log` in the display language in use at the time.
If the log file is larger than 1 MiB when katago-gaas opens it, katago-gaas starts a new file and keeps 1 previous log file.

If no API key was saved during initial setup, katago-gaas also looks for the following files.

| vast.ai | RunPod |
|---|---|
| `%USERPROFILE%\.config\vastai\vast_api_key` | `%USERPROFILE%\.config\runpod\api_key` |

For the order in which katago-gaas looks for API keys, see [Configure settings with environment variables](cli.md#configure-settings-with-environment-variables).

## SSH files

By default, katago-gaas saves these files in the following folder.

```text
%USERPROFILE%\.ssh
```

Both providers share the following files.

| File name | Contents |
|---|---|
| `vast_ed25519` | SSH private key |
| `vast_ed25519.pub` | SSH public key |
| `katago_gaas.conf` | Connection settings for the rented machine. katago-gaas rewrites this file at each startup. |

katago-gaas keeps separate host key records for each provider to verify SSH endpoints.

| vast.ai | RunPod |
|---|---|
| `known_hosts_katago_gaas` | `known_hosts_katago_gaas_runpod` |

| Setting | Records on vast.ai | Records on RunPod | When renting a new instance |
|---|---|---|---|
| Spare instances disabled | By endpoint | By instance ID | katago-gaas recreates the records for that provider. |
| Spare instances enabled | By instance ID | By instance ID | katago-gaas removes only records for instances that no longer exist. |

## LizzieYzy folder

| File name | Contents |
|---|---|
| `config.txt` | LizzieYzy settings. katago-gaas adds the **KataGo (katago-gaas)** engine to this file. |
| `config.txt.katago-gaas.bak` | Backup of the settings before katago-gaas adds the engine. katago-gaas creates this backup only once, if the original configuration file exists. |

Both providers use the same engine.

If you already added the engine under its previous name, **KataGo (vast.ai)**, only the name changes the next time you click **Start**.

## Outbound connections

With the default settings, katago-gaas makes the following connections from your PC.

| Destination | vast.ai | RunPod |
|---|---|---|
| Provider API (HTTPS) | `https://console.vast.ai/api` | `https://api.runpod.io` |
| Rented instance (SSH) | Endpoint assigned to the instance | Endpoint assigned to the instance |

katago-gaas sends each API key to the corresponding provider's API. It does not send usage data.

If you have set an API key for the other provider, katago-gaas also retrieves that provider's instance list when you check the status in the window and at the end of each command.

The rented instance makes the following connections.

| Purpose | Destination |
|---|---|
| Download KataGo | `github.com` |
| Select a model | `katagotraining.org` |
| Download the model | `media.katagotraining.org` |

The watchdog uses the API of the provider you rented the instance from to stop and destroy the instance automatically.

| Item | vast.ai | RunPod |
|---|---|---|
| Watchdog endpoints | Under `https://console.vast.ai/api/v0/instances/` | Under `https://api.runpod.io/v2/pods/` |
| Key used | `CONTAINER_API_KEY` on the instance | `RUNPOD_API_KEY` on the instance |

You do not need to give the watchdog the account API key saved on your PC.

## Stop all charges and uninstall katago-gaas

**Deleting the executable or configuration file alone does not stop charges. Destroy your instances first.**

1. Finish your analysis and select the provider you used from the **Provider:** drop-down list in katago-gaas.
2. Click **Destroy** and wait for katago-gaas to confirm that the instances have been destroyed.
3. Click the third button in the lower left of the window (a purple square with an outward-pointing arrow) to open the **vast.ai console** or **RunPod console**. Check that no KataGo instances remain.
4. If you used both providers, repeat these steps for the other provider.
5. Close katago-gaas and LizzieYzy.
6. Remove **KataGo (katago-gaas)** from the engine list in LizzieYzy. If the engine still has its previous name, remove **KataGo (vast.ai)**.
7. Delete `katago-gaas.exe` and the `%LOCALAPPDATA%\katago-gaas` folder.
8. In `%USERPROFILE%\.ssh`, delete the files listed above that you do not use elsewhere.
9. Delete any keys registered with your provider accounts that you do not use elsewhere.

| Key to delete | vast.ai | RunPod |
|---|---|---|
| API key | Delete it on the [Keys page](https://cloud.vast.ai/manage-keys/). | Delete it under API Keys in [Settings](https://console.runpod.io/user/settings). |
| SSH public key | Delete the public key registered with your account. | No action is needed because katago-gaas does not register the key with your account. |

If you specified an API key using an environment variable or a separate file, delete that setting or file as well unless you use it elsewhere.

To restore your LizzieYzy settings to the state before you added the engine, close LizzieYzy and restore the settings from `config.txt.katago-gaas.bak`. This also undoes any other settings changes you made after the backup was created.
