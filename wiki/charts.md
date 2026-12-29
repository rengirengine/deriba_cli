---
title: Charts, reports and exports
summary: Examine past connection problems in the terminal, and export the measurements as CSV, JSON or SVG.
section: Measurements
order: 8
---

The recorder, a background program that measures your internet connection, stores statistics per minute for 90 days and statistics per hour for 5 years. You can examine them with `deriba show`, `deriba report`, `deriba hops` and `deriba export`, even while the recorder is stopped.

## Select a target and a time window

Targets are the routers, servers and websites in your [configuration](configuration.md). Enter the name of a target, such as `Cloudflare`, or the complete identifier with the name of the group, such as `Internet.Cloudflare`, if more than one target has this name.

By default, `deriba show` displays the last 3 hours, whereas the other three commands use the last 24 hours. You can select another period with these options:

| Option | Period |
|---|---|
| `--last 90m` | the last 90 minutes (`h` stands for hours, `d` for days, `w` for weeks and `y` for years) |
| `--since 2026-12-05` | from the beginning of December 5, 2026, until now |
| `--since 14:00 --until 15:30` | the most recent period from 14:00 to 15:30 |
| `--since yesterday --until today` | the whole previous day |

## Charts

`deriba show` draws the round-trip times and the packet loss of a target in the terminal:

```sh
deriba show Cloudflare --last 24h
```

The line represents the median round-trip time, surrounded by shading that is darker where more pings had similar round-trip times. Digits below the time axis indicate the packet loss in steps of 5%. For example, 2 stands for more than 5% and at most 10%.

Letters below the chart mark events that can explain gaps or sudden changes in the measurements:

| Letter | Event |
|---|---|
| `z` | Your computer was asleep. |
| `o` | The recorder was not running, or it started at this time. |
| `n` | Your computer connected to another network. |
| `v` | Your computer connected to a VPN or disconnected from it. |
| `w` | The Wi-Fi connection changed to another access point or channel. |
| `t` | You tested the connection under load with `deriba load --measure`. |
| `r` | Deriba made or undid a repair. |
| `*` | You added a note, for example with `deriba note "Restarted the router"`. |

## Live measurements

Until you press Control-C, `deriba live` pings one or more hosts every second and updates the results:

```sh
deriba live 1.1.1.1 8.8.8.8        # pings these hosts and does not store the results
deriba live --target Cloudflare    # displays the pings that the recorder sends
```

For a short test, `deriba ping HOST` sends five pings and prints the packet loss, the round-trip times and the jitter, which is the average difference between two consecutive round-trip times.

## Reports

`deriba report` compares all targets and lists those with the highest packet loss first. If you want to find the router that slowed down your connection, use `deriba hops` to compare the round-trip times to the routers along the path to a target before and during the slowdown:

```sh
deriba report --last 3h
deriba hops Cloudflare --since 14:00 --until 14:30
deriba hops Cloudflare --since 14:30 --until 15:00
```

The recorder measures these routers only for targets with the [Traceroute probe](configuration.md#routers-on-the-way) and stores their statistics per minute for 30 days.

## Exports

Depending on the extension of the file name, `deriba export` saves the measurements of a target as a CSV table, a JSON document or an SVG chart:

```sh
deriba export Cloudflare --last 7d --output cloudflare.csv
deriba export Cloudflare --last 7d --output cloudflare.svg
```

Deriba exports at most 1,000 rows to CSV and JSON files and at most 400 rows to SVG charts. If the time window has more minutes, Deriba combines consecutive minutes in one row.

Most commands also print their results as JSON if you add `--json`. See [JSON output](json.md) for the meaning of the fields.
