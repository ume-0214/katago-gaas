# How katago-gaas confirms stop and destroy operations

This page describes how your PC confirms that the GPU has stopped or the instance has been destroyed.

## How katago-gaas determines whether an instance has stopped

| vast.ai | RunPod |
|---|---|
| `actual_status` is `exited` and `intended_status` is `stopped` | `status` is `EXITED` |

Internally, katago-gaas maps RunPod's `EXITED` status to the same status values it uses for vast.ai.

```text
actual_status   = exited
intended_status = stopped
```

If the instance has disappeared from the list, katago-gaas also considers that there is no remaining instance to check for a stop.

katago-gaas treats RunPod's `TERMINATED` status as destroyed.

## Steps to stop or destroy an instance

1. katago-gaas requests a stop and checks whether the instance has stopped for up to about 150 seconds, resending the request about every 20 seconds.
2. If it cannot confirm that the instance has stopped, it tries to destroy it up to 6 times.
3. Even if the destroy API returns success, katago-gaas checks that the target ID has disappeared from the instance list.

Both **Stop** (停止) and `stop` follow this procedure one instance at a time, skipping instances that have already stopped.

At the end of an analysis session, if this procedure fails to confirm that all instances have stopped, katago-gaas retrieves the instance list again. It targets only instances that have not stopped for destruction. It keeps all instances confirmed as stopped, regardless of the spare instance setting or provider.

> 停止を確認できなかったため、停止していないインスタンスがあれば破棄します。
>
> *Could not confirm that all instances stopped. Destroying any instances that have not stopped.*

## What happens when vast.ai rejects a resume request

The resume request remains queued even while the instance is stopped. When a GPU becomes available, the instance starts automatically and charges begin. To prevent this, katago-gaas immediately destroys the instance regardless of the spare instance setting.

If katago-gaas cannot confirm that the instance has been destroyed, it exits with exit code 1 without trying to resume another spare instance or rent a replacement instance. During cleanup, `cleanup` skips the stop request and tries to destroy the instance again.

> 再開を断られたインスタンス 12345678 は、後からひとりでに起動することがあるので破棄します
>
> *Destroying instance 12345678 because its resume request was rejected and it may start automatically later.*

## Stop and destroy requests during startup

**Stop** and destroy requests without IDs (including when you select all instances in the window) follow these steps.

1. katago-gaas uses `.cancel` to signal the startup process to cancel and tries to stop or destroy the target instances.
2. If startup is in progress, it waits for the startup process to finish.
3. It tries to stop or destroy the instances again, including any that started in the meantime, and checks the instance list one last time.

Destroy requests with specific IDs (including when you select only some instances in the window) do not write `.cancel`.

1. katago-gaas acquires `.start.lock`. If it cannot acquire the lock, it destroys nothing and returns exit code 1.
2. It destroys only instances with the same label and one of the specified IDs.
3. It checks that the target IDs have disappeared from the instance list, then releases the lock.

If you close the window while a command is running and katago-gaas hands the destroy operation over to another process, it passes along the specified IDs. The new process waits up to 60 seconds to acquire the lock.

## How katago-gaas handles Windows sign-out and shutdown

katago-gaas requests a stop for the instance in use and tries to hand cleanup over to another process. Stop confirmation in this situation remains untested.
