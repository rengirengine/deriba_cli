---
title: Migrate from SmokePing
summary: Continue to use an existing SmokePing configuration with Deriba.
section: Measurements
order: 14
---

Deriba can read the configuration file of SmokePing. Check the file for settings that Deriba does not support, and start the recorder, the background program that measures the targets:

```sh
deriba config check --config /etc/smokeping/config
export DERIBA_CONFIG=/etc/smokeping/config
deriba start
```

The recorder stores its measurements in the folder `datadir`, to which it requires write access. Deriba does not change the files of SmokePing and cannot import their measurements.

## Differences

SmokePing sends a group of pings every few minutes, whereas Deriba distributes the pings evenly over time. For this reason, these settings have a different effect:

| Setting | Effect in Deriba |
|---|---|
| `step` and `pings` | Deriba divides `step` by `pings` to calculate the time between two pings. For example, 20 pings in 300 seconds become one ping every 15 seconds. If you want to ping the targets every second, delete both settings. |
| `pattern` of an alert | The values stand for consecutive minutes instead of steps. Adapt the patterns before you use the [alerts](alerts.md). |
| `timeout` | Deriba waits at most 10 seconds for a response. |
| `binary`, `forks` and `offset` | Deriba ignores these settings, because it measures all targets at the same time without programs such as `fping`. |

## Features that are not available

Before you start the recorder, delete the settings that `deriba config check` reports as errors. Deriba ignores the features for which it prints a warning.

| Feature of SmokePing | Result of the check |
|---|---|
| Probes other than FPing, FPing6, DNS, TCPPing and Curl | error |
| The setting `extraargs` of the Curl probe | error |
| Distributed measurements with slaves | warning |
| Web interface, and transfer of the measurements to InfluxDB | warning |
| The settings `mailhost`, `mailuser` and `mailpass` | warning. Enter the path of a mail program in `sendmail` instead. |
