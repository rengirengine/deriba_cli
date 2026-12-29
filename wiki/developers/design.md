# Design

## Components

| Component | Language | Task |
|---|---|---|
| `deriba` | Go | commands, configuration, probes, statistics, data files, charts, diagnosis and repairs |
| `deriba worker` | Go | pings the targets and writes the results; the same program as `deriba` |
| `deribad` | C# | supervises the worker, tracks alerts, sends notifications, records events and serves the [local API](../api.md) |
| helper | Go | makes repairs that require root; the same program as `deriba`, started by launchd |

`deribad` is an ASP.NET Core program, compiled to a native executable. It starts the worker and communicates with it through the [worker protocol](protocol.md). It never measures anything itself, so all numbers come from the same Go code.

The files contain facts only: pings, minutes, silences, routes, the link and events. The commands calculate the diagnosis and the outages when they run. A changed rule therefore also applies to old measurements, and the commands work while the recorder is stopped.

Other programs, including the Mac app, use Deriba through its commands and their [JSON documents](../json.md). They do not read the data files, because their format can change.

## Measuring

- **Time of a ping**: The kernel records the arrival of a packet (`SO_TIMESTAMP`), so the round-trip time does not include delays of the worker.
- **Sleep**: The recorder compares the time of day with a clock that stands still during sleep. A difference of more than half a second is a sleep. Lost pings directly before and after it do not count.
- **Router**: `_gateway` is the gateway of the default route that the kernel uses. Behind a VPN, it is the router of the local network.
- **Changes of the network**: Every 5 seconds, the recorder connects a UDP socket to a public address without sending a packet, and reads the source address and the interface.
- **Networks with IPv6 only**: The probes determine the NAT64 prefix with a query for `ipv4only.arpa` (RFC 7050) and translate IPv4 addresses.
- **Routes**: The Traceroute probe sends echo requests with a limited time to live. All targets share the first routers, so the targets take turns, one second apart.

## Diagnosis

`internal/analysis` receives the measurements and returns the complete document. It does not know the files, the configuration or the probes, so it can analyze the measurements of another computer. The tests in this package describe all rules.

The most important principle is caution: Deriba names the provider only if at least two targets on the internet failed while the router lost far fewer pings. It assumes that the router restarted if the router was silent shortly before, because a router responds to pings some minutes before it is connected again.

## Alerts

The worker matches the patterns against the latest minutes. `deribad` keeps the active alerts and these minutes in `alerts.json`, so an alert survives a restart.

- Only the minutes after the last gap count. An active alert remains active while its pattern could still match with the missing minutes.
- Minutes without a route to the internet do not count.
- If a reload removes an alert or changes its target, the alert ends. Its recipients receive a message if it uses `edgetrigger = yes`.
- At most 8 deliveries run at the same time. Messages for the same alert, target and recipient are delivered in their order, and a new message replaces one that is still waiting.

## Data files

| Path | Content | Retention |
|---|---|---|
| `pings/` | one file of JSON lines per hour with all pings and [records](../json.md#deriba-records) | 168 files, about 7 days |
| `silences/` | silences, changes of networks and targets, and corrections of the clock | 40 files of 4 MiB, about 5 years |
| `routes/` | changes of the routes | 10 files of 4 MiB |
| `history/` | the statistics of each minute and hour | minutes for 90 days, or 30 days for routers; hours for 5 years |
| `names/routers.json` | DNS names of routers | 7 days |
| `computer.json` | the random identifier of this computer | |
| `recorder.lock` | the lock of the running recorder | |

The recorder writes each ping to the log first and calculates everything else from the log. After a crash, it reads the latest file again and completes the other files. The tests cut the log at many positions to verify this.

Files in `history/` have a fixed size and consist of two rings, one for minutes and one for hours. The time determines the position of a row, and each row has a checksum.

Numbers of records and events never repeat with different content, because servers use them to detect duplicates. After a start, the recorder therefore leaves a gap.

## Repairs

`internal/repair/table.go` is the complete list of repairs. The engine writes the old settings to a file before it changes them, and the recorder restores them after an interruption. The helper accepts the name of a repair only, and it verifies the user, the rules and the problem itself.
