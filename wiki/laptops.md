---
title: Laptops, VPNs and hotspots
summary: How sleep, battery power, mobile networks and VPNs affect the measurements.
section: Measurements
order: 12
app: yes
---

## Sleep

Deriba neither keeps your computer awake nor measures the connection while the computer is asleep. In the charts, you can see this time as a gap, which does not count as an outage.
<!-- command line -->

During a long measurement on a Mac, `caffeinate` prevents the Mac from falling asleep unless you close the lid:

```sh
caffeinate -i deriba ping --count 600 1.1.1.1
```
<!-- end -->

## Battery

On battery power and in Low Power Mode, Deriba saves energy by sending the pings, the short messages with which it measures the connection, every 5 seconds instead of every second. Therefore, it detects outages about 10 seconds later.<!-- command line --> To keep the usual interval, set `pace = fixed` in the [configuration](configuration.md#interval).<!-- end -->

## Hotspots and mobile networks

With its initial settings, Deriba transfers about 5 MB of mobile data per hour over the hotspot of your phone, or about 3.5 MB on battery power. It uses most of this data to load a website once a minute.

The round-trip times, the times between the pings and their responses, vary in mobile networks, because phones turn off their radio between two pings. In trains and cars, pings are often lost. Stop the recording during the trip if you do not want to receive notifications about these problems.

## VPNs

The pings to servers on the internet pass through the VPN, like the data of your other programs, while the pings to your router do not. If all servers on the internet respond more slowly at the same time while the router responds normally, the VPN is probably the cause. Deriba does not detect when a VPN app changes to another VPN server without disconnecting first.

## Occasional slow pings

AirDrop, AirPlay and searches for Wi-Fi networks interrupt the Wi-Fi connection for a fraction of a second. Firewall and VPN apps delay the first packet of new connections. After a change of the network, the first ping also takes longer than the following pings.

These delays do not affect the median of the round-trip times, and indicate a problem only if they occur during most of the minutes.

## Tor and proxies

Deriba always connects directly to the servers that it measures, and cannot measure the connections of your browser through Tor or a proxy.
