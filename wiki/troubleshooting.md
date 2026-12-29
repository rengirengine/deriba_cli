---
title: Troubleshooting
summary: Solutions for problems with Deriba itself, such as lost pings and missing notifications.
section: Repairs
order: 7
app: yes
---
<!-- command line -->

First run `deriba doctor`, which checks the configuration, the permissions, the network and the recorder, and prints instructions for most of the problems that it finds.
<!-- end -->

## The router is not responding although websites are reachable

macOS 15 and later block the pings, the short messages with which Deriba measures your router, until you allow access to the local network. Open System Settings, select Privacy & Security and then Local Network, and turn on Deriba. VPN apps can also block the local network until you allow access to it in their settings. If the router still does not respond, it probably ignores all pings, which does not affect your connection.

## All pings are lost

Firewall apps such as LuLu and Little Snitch block new programs until you allow them. Allow Deriba in the firewall app, and repeat this step after updates of Deriba.
<!-- command line -->
On Linux, Deriba may require [an additional permission](install.md#permissions-on-linux) to send pings.
<!-- end -->

Networks that require you to sign in, for example in hotels and trains, block all pings until you have signed in. Company networks can block pings permanently.

## Notifications do not appear

Open System Settings, select Notifications and then Deriba, and allow the notifications. You can test them with "Send Test Notification" in the settings of the app, under Notifications.
<!-- command line -->
In the terminal, `deriba alerts send-test packetloss` also sends a test notification. If you installed Deriba without its notifier app, allow the notifications of Script Editor instead.
<!-- end -->

## Servers are unreachable after a repair

[Undo the repair](repairs.md#undo-a-repair) if the servers of your company are reachable only through the VPN<!-- not app store -->, the proxy or the DNS server<!-- end --> that you used before.

## The charts have gaps

Deriba does not measure while your computer is asleep, or while the recorder, the background program that measures your connection, is stopped.<!-- not app store --> To start the recorder whenever you log in, turn on "Start recording at login" in the settings of the app, under General.<!-- end --><!-- command line --> Without the app, run `deriba service install` in the terminal.<!-- end --> For other unusual measurements, see [Laptops, VPNs and hotspots](laptops.md).

<!-- not app store -->
## Your Mac is still connected to a company

In the settings of the app, select General and then "Disconnect" next to "Company", or run `deriba disconnect` in Terminal. If Deriba runs for all users of the Mac, an administrator has to add `sudo` to this command. Only an administrator of the company can disconnect Macs that are connected through a configuration profile.
<!-- end -->
<!-- command line -->

## The recorder does not start

`deriba start` prints the reason. You can find the complete log in the state directory, whose path `deriba config paths` prints. If systemd starts the recorder on Linux, read the log with this command:

```sh
journalctl --user -u deriba.service
```

If the path of the socket is too long, set the environment variable `XDG_STATE_HOME` to a directory with a shorter path.

## A target does not have measurements

The first results of new targets are available within three minutes. Afterwards, run `deriba status` to read the errors of the latest minute, and `deriba config explain TARGET` to see which host and which probe, the method of measurement, Deriba uses. Sleep and interruptions of the recorder also cause gaps. To list their times, run this command:

```sh
deriba events --last 24h --kind computer_woke --kind storage_failed --kind worker_exited
```

## All pings are lost in networks without IPv4

The recorder can send the pings over IPv6 if the sections of the probes ICMP and Traceroute contain the setting `ipversion = auto`. Add this setting if you created your configuration with an older version of Deriba.

## E-mail alerts do not arrive

The program `/usr/sbin/sendmail` of macOS does not deliver e-mails unless you configure it. In the configuration of Deriba, set `sendmail` to a program such as msmtp, which sends the e-mails through your e-mail provider.
<!-- end -->
