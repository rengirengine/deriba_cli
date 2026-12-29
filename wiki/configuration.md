---
title: Configuration
summary: Define the routers, servers and websites that Deriba measures, and the time between the pings.
section: Measurements
order: 9
---

Edit the configuration file of Deriba if you want to measure your own servers or change the time between the pings. `deriba config init` creates this file at `~/.config/deriba/config`, with comments about the settings and in the format of the older program [SmokePing](smokeping.md).

After a change, check the file for errors and load it:

```sh
deriba config check
deriba reload
```

If the file contains errors, the recorder, which measures your connection in the background, continues to use the previous configuration.

## Targets

In the section `*** Targets ***`, you define the routers, servers and websites that the recorder measures. `+` marks the beginning of a group, while `++` marks a target within this group. Settings at the beginning of the section or a group, such as the measurement method in `probe`, apply to all of its targets.

```
*** Targets ***
probe = ICMP

+ Local
++ Gateway
host = _gateway

+ Internet
++ Cloudflare
host = 1.1.1.1
```

`_gateway` stands for the router of your current network. Keep the router and at least two servers on the internet in your configuration, because Deriba compares their measurements to [find the cause of a problem](diagnosis.md).

## Probes

Select the measurement method with the setting `probe`:

| Probe | Measurement |
|---|---|
| `ICMP` | the round-trip times of pings to the target |
| `Traceroute` | the round-trip times of pings to the target and to all responding routers along the path, the IP addresses of these routers, and changes to the route |
| `TCPPing` | the time to open a TCP connection to the target, on port 80 unless you set `port` |
| `DNS` | the response time of a DNS server |
| `Curl` | the time to load a web page, including the name resolution and the TLS handshake |

`ICMPv6` and `Traceroute6` always use IPv6. You can print all settings of a probe with their default values, for example with `deriba probes DNS`.

## Interval

The interval is the time between two pings to the same target. To save energy, the recorder uses intervals that are five times as long, up to 60 seconds, on battery power and in Low Power Mode:

| Measurement | Plugged in | On battery power or in Low Power Mode |
|---|---|---|
| Ping to a target | 1 second | 5 seconds |
| Ping to a router along the path | 5 seconds | 25 seconds |
| DNS query or TCP connection | 10 seconds | 50 seconds |
| Website | 60 seconds | 60 seconds |

You can set `interval` to a value from 1 to 60 seconds for a probe, a group or a target, whose own value takes precedence. `deriba config explain TARGET` prints the settings of a target and the lines of the configuration that define them.

With `pace = fixed`, the recorder does not extend the interval. In this example, it pings the target every second, even on battery power:

```
++ VPN
host = vpn.example.com
interval = 1
pace = fixed
```

## Routers on the way

If you want to find the router at which your connection becomes slow, set `probe = Traceroute` for a target on the internet, and compare the results with [`deriba hops`](charts.md#reports). You can change the time between two pings to the same router with `routeinterval`, from 1 to 60 seconds. On Linux, this probe requires [an additional permission](install.md#permissions-on-linux).

The statistics of a target occupy up to 26 MB of disk space, or up to 155 MB if the recorder also measures ten routers along the path.

## File locations

| Files | Default location | Option or setting for another location |
|---|---|---|
| Configuration | `~/.config/deriba/config` | `--config FILE` or `DERIBA_CONFIG` |
| Measurements | `~/.local/share/deriba` | `datadir` in `*** General ***` |
| Log, events and socket | `~/.local/state/deriba` | `XDG_STATE_HOME` |
| License and rules | `~/.config/deriba` | `XDG_CONFIG_HOME` |

`deriba config paths` prints the locations on your computer. If an administrator installed the recorder for all users of a Mac, the files are in `/Library/Application Support/Deriba`.

After you have changed `datadir`, which must be an absolute path, restart the recorder with `deriba stop` and `deriba start`.

## Included files, comments and names

`@include FILE` inserts the content of another file. Relative paths refer to the folder of the file that contains this line. `#` starts a comment, even within quotation marks. The identifiers of two targets, such as `Internet.Cloudflare`, must differ in more than their capitalization.
