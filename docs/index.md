# katago-gaas

katago-gaas lets you use the Go AI KataGo through LizzieYzy on your Windows PC. KataGo runs on a GPU rented by the hour (GPU as a Service).
The supported providers are vast.ai and RunPod. You can choose a provider in the window.
When you close LizzieYzy, katago-gaas automatically stops the GPU.

![The katago-gaas window during analysis on an RTX 4090 on RunPod](images/screenshot-main.png)

The window and its messages are in Japanese. This documentation quotes them as displayed and adds English translations.

## How to stop all charges

When you stop the GPU, the disk containing KataGo and the model is kept for your next session.

**Disk charges still apply while the instance is stopped. To stop all charges, click Destroy (破棄).**

Switching providers does not stop or destroy instances on the previous provider.

If katago-gaas cannot confirm that an instance has stopped or been destroyed, check its status in the console of the provider you used ([vast.ai](https://console.vast.ai/instances/) / [RunPod](https://console.runpod.io/pods)).

## Download katago-gaas

Download `katago-gaas.exe` from [GitHub Releases](https://github.com/ume-0214/katago-gaas/releases).
