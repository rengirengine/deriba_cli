---
title: Outages and reports for your provider
summary: Read the times of past outages, and send your internet provider a report about them.
section: Repairs
order: 6
app: yes
---

The recorder is a background program that sends pings to its targets, for example your router and servers on the internet, and waits for the responses. It stores the start and the end of all outages, which you can see on the page Outages of the app.
<!-- command line -->

```console
$ deriba outages --last 24h
Last 24 hours (2026-12-22 08:00 to 2026-12-23 08:00 CET): 1 outage, 1 period of packet loss and 1
period without a network connection.

start                end                  duration     interrupted  kind           loss %  location
2026-12-23 02:35:12  2026-12-23 03:01:47  26 min 35 s  25 min 57 s  outage           98.2  internet provider
2026-12-23 07:05:00  2026-12-23 07:13:00  8 min        -            packet loss      18.5  Wi-Fi
2026-12-23 07:50:20  2026-12-23 07:54:37  4 min 17 s   -            not connected   100.0  this computer
```
<!-- end -->

Deriba lists the outages, during which none of the targets on the internet responded. It also lists the periods of packet loss, during which more than half of these targets lost at least 5% of their pings for two minutes or longer. Periods in which your computer was not connected to a network are marked as "not connected" and do not count as outages of your internet provider. Deriba does not record any problems while your computer is asleep.

## Send a report to your provider

If your internet provider asks for details about the outages, send a report with their times, the packet loss and the method of measurement. Deriba includes only the problems that began between your router and the internet while a VPN was not connected, and omits your IP address and the name of your computer. In the app, select "Report for Provider" on the page Outages.<!-- command line --> In the terminal, save the report in a file:

```sh
deriba outages --last 30d --report > outages.txt
```
<!-- end -->

Deriba considers only the network that you used at the end of the time window.<!-- command line --> If you have moved to another network since then, select an earlier end with `--until`.<!-- end --> After the trial, the report requires [the full version](install.md#license).

Read the report before you send it. Deriba cannot distinguish an outage of the provider from the failure of a modem or a second router that is connected between your router and the provider. If this device has an IP address in your network, add it to the [targets](configuration.md#targets). Deriba can then recognize that this device has failed. Deriba can also mistake a restart of your router for an outage of the provider if the router restarted while your computer was asleep, or required more than five minutes to connect again.

## Add a note

You can write notes about events that Deriba cannot detect, such as the visit of a technician. Deriba marks the times of the notes in the charts. In the app, select "Add Note" in the menu File.<!-- command line --> In the terminal, enter the text after `deriba note`:

```sh
deriba note "The technician replaced the modem."
```
<!-- end -->
