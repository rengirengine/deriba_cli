---
title: Find the cause of a problem
summary: How Deriba determines whether Wi-Fi, the router, a VPN or your internet provider causes a problem.
section: Repairs
order: 5
app: yes
---

Deriba sends pings, short messages that other devices return immediately, to your router and to servers on the internet. If the servers respond slowly or lose pings while the router responds normally, the problem is between your router and the internet, for example in the network of your internet provider. In the app, select "Show Reasons" on the page Overview to read the measurements that indicate the cause.
<!-- command line -->

In the terminal, `deriba diagnose` prints the cause and the measurements:

```console
$ deriba diagnose
The problem is in your Wi-Fi connection.

The router responds slowly (83.0 ms instead of the usual 2.45 ms). The computer is connected to the
router over Wi-Fi (en0). The signal is weak (-78 dBm). The targets on the internet have the same
problem, because their pings also pass through the router.

Move the computer closer to the router or Wi-Fi access point, or remove obstacles between them.
```

Deriba examines the last 5 minutes unless you select an earlier period:

```sh
deriba diagnose --since 02:35 --until 03:01
```
<!-- end -->

## Possible causes

Deriba considers routers and servers slow if the round-trip time, the time between the ping and the response, is at least twice the usual value and at least 20 ms higher. The usual value is the median of the previous 7 days in the same network. Routers and servers respond normally if they are not slow and lose less than 5% of the pings.

| Cause | Measurements |
|---|---|
| Wi-Fi | Your computer uses Wi-Fi, and neither the router nor the servers respond normally. |
| Local network | Your computer uses a network cable, and neither the router nor the servers respond normally. |
| Router | Another device that Deriba measures in your network responds normally, while the router and the servers do not. |
| Internet provider | The router responds normally while the servers on the internet do not, and a VPN is not connected. |
| VPN or internet provider | The router responds normally while the servers on the internet do not, and a VPN is connected. Disconnect the VPN for a minute to determine whether it causes the problem. |
| VPN | Since the VPN connected, the servers have responded more slowly. |
| DNS server | The DNS server does not return the addresses of websites. |
| IPv6 or IPv4 | Servers respond normally over only one of these two versions of the internet protocol. |
| Single servers | At least one server does not respond normally, while the others do. |
| Your own traffic | The servers do not respond normally while your computer sends or receives data at half of its highest recorded rate or more. |

Deriba cannot determine the cause if the router ignores pings, as in many hotels, if you measure only one server on the internet, or if the servers lost their pings at different times.

## Wi-Fi signal

Signals of -60 dBm or more are strong, while signals below -70 dBm are weak and can cause lost pings. The signal is also weak if it is less than 15 dB above the noise, the interference from other devices. You can improve the signal by moving your computer closer to the router or by removing obstacles between them. In the app, both values are on the page Wi-Fi.
<!-- command line -->

```sh
deriba link               # the signal, the link rate and the traffic
deriba link --follow      # the current traffic and signal, every second
```
<!-- end -->

## Slow connections during downloads

Routers can delay the packets of all other programs during a large download or upload. You can measure this delay with "Test Connection Under Load" on the page This Mac of the app<!-- command line -->, or with `deriba load --measure` on a Mac<!-- end -->. The test uses the full speed of your connection for about 20 seconds. If the round-trip time at least doubles during the test and increases by 50 ms or more, a router with smart queue management (SQM) can solve the problem.
<!-- command line -->

## Routers along the path to a server

If you want to find the router that slowed down your connection, use `deriba hops` to compare the round-trip times to the routers before and during the slowdown. The target must use the [Traceroute probe](configuration.md#routers-on-the-way), which also pings all routers along the path.

Many routers respond to pings with a low priority. Therefore, lost pings at a router indicate a problem only if the following routers and the target also lose pings.
<!-- end -->
