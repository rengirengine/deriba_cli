---
title: Run the recorder
summary: Start the recorder at login, run it for all users of a Mac and connect Prometheus.
section: Measurements
order: 11
---

Deriba can record outages, send notifications and make automatic repairs only while the recorder, the background program that measures your connection, is running.

| Command | Purpose |
|---|---|
| `deriba start` | starts the recorder in the background |
| `deriba stop` | stops the recorder until you start it again, or until the next login if you use the login service |
| `deriba status` | shows the results of the latest minute and the active alerts |
| `deriba reload` | applies the changed configuration without restarting the recorder |
| `deriba events` | lists recorded events, such as sleep, network changes and repairs |

## Start at login

Install the login service, with which launchd on macOS or systemd on Linux starts the recorder whenever you log in and restarts it after an unexpected end:

```sh
deriba service install
```

To see the changes before the installation, add `--dry-run`. Repeat the installation after you have moved Deriba or changed `PATH`, `DERIBA_CONFIG` or an XDG variable, because the login service uses the earlier values until then. `deriba service uninstall` removes the login service.

On Linux without systemd, run `deriba start` in a script that your system executes at login.

## Run for all users of a Mac

If more than one person uses the Mac, or if you want to measure the connection before anybody logs in, install the recorder for all users:

```sh
sudo deriba service install --system
```

This recorder runs under its own account without administrator rights. The command also installs [the helper](repairs.md#the-helper), a small background program with administrator rights that makes repairs. The programs of Deriba must belong to root, as they do after an installation with [the package](company.md).

Login services that users installed earlier no longer have an effect. `deriba doctor` reports them, and the users can remove them with `deriba service uninstall`.

`sudo deriba service uninstall --system` undoes the temporary repairs, and deletes this recorder, the helper and all measurements.

## Prometheus

Prometheus can read the latest minute of all targets at an address that you specify:

```sh
deriba service install --metrics-address 127.0.0.1:9375
```

If you do not use the login service, add the same option to `deriba start`. Then add Deriba to the configuration of Prometheus:

```yaml
scrape_configs:
  - job_name: deriba
    static_configs:
      - targets: ["127.0.0.1:9375"]
```

When Prometheus runs on another computer, specify an address of your local network instead. For the recorder for all users, run the command with `sudo` and `--system`. This recorder keeps the address after later installations and updates of the package until you specify another address or an empty value.

## Problems during the recording

The recorder restarts its measuring program if this program ends unexpectedly or does not respond. While the disk is full, the recorder keeps the measurements of several hours in memory, and writes them when space is available again. You can see the reasons for the resulting gaps in the event log:

```sh
deriba events --last 7d --kind worker_exited --kind storage_failed
```
