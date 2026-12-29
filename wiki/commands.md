---
title: Commands
summary: All commands, common options and exit statuses.
section: Reference
order: 20
---

Run `deriba help COMMAND` to read the options of a command in the terminal, or `deriba help` to list all commands.

## Repairs and questions

| Command | Purpose |
|---|---|
| `deriba` | checks the internet connection and offers a repair if Deriba finds a problem |
| `deriba fix [REPAIR]` | [repairs](repairs.md) the internet connection without asking you first |
| `deriba undo [RECORD]` | undoes the latest repair or an older one |
| `deriba log` | lists the repairs with their times and results |
| `deriba helper install` | installs [the helper](repairs.md#the-helper) for repairs that require administrator rights |
| `deriba ask TEXT` | answers a question about your connection or follows an [instruction](questions.md) |
| `deriba llm connect` | connects [Claude or ChatGPT](questions.md#connect-claude-or-chatgpt) with your own API key |
| `deriba mcp` | gives the apps of Claude and ChatGPT access to your measurements |

## Connection to your company

| Command | Purpose |
|---|---|
| `deriba connect LINK` | connects this computer to the dashboard of your [company](company.md) |
| `deriba disconnect` | disconnects this computer from your company |
| `deriba agents` | allows your company to send tasks to [Claude Code or Codex](agents.md), or withdraws this permission |

## Current measurements

| Command | Purpose |
|---|---|
| `deriba ping HOST` | pings hosts and prints their packet loss and round-trip times |
| `deriba live HOST` | pings hosts continuously and updates the results every second, without storing them |

## Recorded measurements

| Command | Purpose |
|---|---|
| `deriba show TARGET` | draws a [chart](charts.md) of the round-trip times and the packet loss |
| `deriba diagnose` | determines whether Wi-Fi, the router or your internet provider has a [problem](diagnosis.md) |
| `deriba outages` | lists the [outages](outages.md) and the periods of packet loss, or writes a report for your internet provider |
| `deriba report` | compares the packet loss and the round-trip times of all targets |
| `deriba hops TARGET` | lists the routers along the path to a target, and the changes to the route |
| `deriba link` | shows the traffic and the Wi-Fi signal of this computer |
| `deriba load` | compares the round-trip times with and without heavy traffic |
| `deriba export TARGET` | saves the measurements of a target as a CSV, JSON or SVG file |

## Configuration

| Command | Purpose |
|---|---|
| `deriba config` | creates, checks, explains or locates the [configuration file](configuration.md) |
| `deriba alerts` | lists, explains or tests the [alerts](alerts.md) |
| `deriba probes` | lists the measurement methods (probes) and their settings |

## Recorder

| Command | Purpose |
|---|---|
| `deriba start` | starts the [recorder](recorder.md), which measures the targets in the background |
| `deriba stop` | stops the recorder |
| `deriba reload` | applies the changed configuration without restarting the recorder |
| `deriba status` | shows the results of the latest minute and the active alerts |
| `deriba events` | lists recorded events, such as alerts, network changes and sleep |
| `deriba records` | prints the recorded measurements as JSON for other programs |
| `deriba note TEXT` | adds a note to the charts and to the list of events |
| `deriba service install` | starts the recorder automatically whenever you log in |
| `deriba doctor` | finds problems with the configuration, the network or the recorder |

## Other commands

| Command | Purpose |
|---|---|
| `deriba completion SHELL` | prints a script that completes commands and targets with the Tab key in bash, zsh or fish |
| `deriba license` | shows the state of your license, or adds a [license key](install.md#license) |
| `deriba version` | prints the version of Deriba |
| `deriba help wiki` | lists the pages of this wiki, which you can also read in the terminal |

## Common options

Most commands accept `--json`. All commands for recorded measurements accept the options for the configuration file and the time window.

| Option | Purpose |
|---|---|
| `--json` | prints the results as [JSON](json.md) for scripts and other programs |
| `--config FILE` | reads this configuration file instead of the default one |
| `--last SPAN` | selects a time window that ends now, such as `90m`, `7d` or `1y` |
| `--since TIME`, `--until TIME` | select the start and the end of the time window, such as `14:00`, `yesterday` or `"2026-12-05 14:00"` |

## Exit status

| Status | Meaning |
|---|---|
| 0 | The command succeeded. |
| 1 | The command failed and printed the reason to standard error. `deriba` and `deriba fix` also return 1 while the internet connection has a problem, `deriba ping` and `deriba live` if a host did not respond, and `deriba doctor` if it found a problem that you have to solve. `deriba config check` returns 1 if the file contains errors, and `deriba alerts send-test` if a message could not be delivered. |
| 2 | The command line is invalid, for example because of an unknown option. |

`deriba diagnose` and `deriba outages` return 0 even if they report a problem with the connection, as do `deriba` and `deriba fix` with `--json`.
