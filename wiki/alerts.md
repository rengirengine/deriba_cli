---
title: Alerts
summary: Receive a notification, an e-mail or a push message about packet loss and long round-trip times.
section: Measurements
order: 10
---

Deriba can notify you when one of the routers, servers and websites in your [configuration](configuration.md) loses packets or responds slowly. The configuration that `deriba config init` creates already defines two alerts:

| Alert | Condition |
|---|---|
| `packetloss` | At least 10% of the pings were lost in each of three minutes, with at most one other minute between two of them. |
| `latency` | The median round-trip time exceeded 100 ms in five consecutive minutes. |

You receive one message when an alert starts, with the cause if it is known, and another one when the alert ends. To avoid repeated messages, `packetloss` ends 15 minutes after its condition was last met, and `latency` after 10 minutes. Deriba ignores periods in which your computer was asleep or not connected to a network.

## Define an alert

Add a section to `*** Alerts ***`, and enter its name in the `alerts` setting of the targets or groups that you want to monitor. This alert starts after two consecutive minutes with packet loss:

```
+ repeatedloss
type = loss
pattern = >0%,>0%
edgetrigger = yes
```

The elements of the pattern stand for consecutive minutes, the last one for the most recent minute. Deriba compares them with the packet loss if you set `type = loss`, and with the median round-trip time in milliseconds if you set `type = rtt`. If you omit `edgetrigger = yes`, you receive a message every minute until the condition is no longer met.

| Element | Condition |
|---|---|
| `>10%` or `>=10%` | The packet loss was higher than 10%, or at least 10%. Deriba ignores a single lost ping unless it was the only ping of the minute. |
| `*3*` | Up to three minutes with any values can precede the next element. At the end of a pattern, `*3*` prolongs the alert by up to three minutes. |
| `==U` | All pings of the minute were lost. This element requires `type = rtt`. |

Before you use a pattern, print its explanation and test it with invented values, beginning with the oldest minute:

```sh
deriba alerts explain packetloss
deriba alerts test --pattern '>0%,>0%' --history '0,5,10'
```

Afterwards, load the changed configuration with `deriba reload`.

## Recipients

Enter the recipients of all alerts in the setting `to` of `*** Alerts ***`, separated by commas. You can select other recipients for a single alert with `to` in its section, or add recipients for the alerts of a target or a group with `alertee`.

| Recipient | Delivery |
|---|---|
| `notification` | a desktop notification of macOS or Linux |
| `admin@example.com` | an e-mail, which Deriba sends with `/usr/sbin/sendmail` or with the program in the setting `sendmail` of `*** General ***` |
| `\|/path/to/program` | a program that receives the alert, the target and the latest measurements as arguments and must end within 60 seconds |

You can send a test message to all recipients of an alert while the recorder, the background program that measures your connection, is running:

```sh
deriba alerts send-test packetloss
```

## Push messages with ntfy

The service [ntfy](https://ntfy.sh) can deliver the alerts to your phone. Install its app and subscribe to a topic whose name is difficult to guess, because everybody who knows the name can read the messages.

Save this script as `/usr/local/bin/deriba-ntfy`, replace `your-secret-topic` with the name of your topic, and make the file executable:

```sh
#!/bin/sh
# Arguments: alert, target, packet loss, round-trip times, host, 1 (started) or 0 (ended)
case "$6" in
  1) state="started" ;;
  0) state="ended" ;;
  *) state="is active" ;;
esac
[ "$DERIBA_ALERT_TEST" = 1 ] && state="test"
curl -fsS -H "Title: $1 $state: $2" -d "$3, $4" https://ntfy.sh/your-secret-topic
```

Then add the script to the recipients in `*** Alerts ***` and run `deriba reload`:

```
to = notification, |/usr/local/bin/deriba-ntfy
```
