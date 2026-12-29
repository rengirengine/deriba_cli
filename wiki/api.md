---
title: Local API
summary: Read the state of the recorder, its events and its Prometheus metrics over HTTP in your own programs on this computer.
section: Reference
order: 22
---

Your own programs can communicate over HTTP/1.1 with the recorder, the background program that measures your connection. The recorder, whose process is called `deribad`, listens on a Unix socket to which only the account that runs the recorder has access. `deriba config paths` prints the path of the socket.

```sh
curl --unix-socket "${XDG_STATE_HOME:-$HOME/.local/state}/deriba/deribad.sock" \
  http://localhost/v1/status
```

If a request fails, the response contains the reason in `error_message`. The status 404 with a message that begins with `unknown endpoint` indicates that the recorder is older than your program. After the status 503, repeat the request later, because the recorder is busy, stopping or restarting its processes. Responses to invalid HTTP, such as a request over HTTP/1.1 without a `Host` header, do not have a body.

## GET /v1/status

```json
{
  "daemon_process_id": 4242,
  "daemon_version": "0.9.0",
  "worker_version": "0.9.0",
  "worker_problem": null,
  "started_at_unix_seconds": 1700000000,
  "configuration_path": "/Users/me/.config/deriba/config",
  "metrics_address": "127.0.0.1:9375",
  "is_serving_metrics": true,
  "measured_target_count": 1,
  "measured_until_unix_seconds": 1700002380,
  "targets": [
    {
      "target_identifier": "Internet.Cloudflare",
      "host": "1.1.1.1",
      "probe_name": "ICMP",
      "probe_type": "ICMP",
      "interval_seconds": 1,
      "route_interval_seconds": null,
      "last_minute": {
        "address": "1.1.1.1",
        "sent": 60,
        "lost": 3,
        "not_sent": 0,
        "measured_seconds": 60,
        "loss_percent": 5,
        "reason": "no_answer",
        "median_milliseconds": 12.34,
        "jitter_milliseconds": 0.8,
        "fastest_milliseconds": 11.9,
        "slowest_milliseconds": 31.2,
        "message": null
      },
      "active_alerts": [
        {"alert_name": "packetloss", "raised_at_unix_seconds": 1700002380}
      ]
    }
  ],
  "last_wake": {"woke_at_unix_seconds": 1700001020, "slept_seconds": 420},
  "network": {"description": "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1",
              "since_unix_seconds": 1700001050},
  "link": {"interface_name": "en0", "tunnel_interface_names": [],
           "received_bits_per_second": 1250000, "sent_bits_per_second": 310000,
           "wifi": {"network_name": "Home", "access_point": "aa:bb:cc:dd:ee:ff", "channel": 36,
                    "band_gigahertz": 5, "channel_width_megahertz": 80, "signal_dbm": -52,
                    "noise_dbm": -94, "transmit_rate_megabits_per_second": 866, "phy_mode": "802.11ac"},
           "observed_at_unix_seconds": 1700002380}
}
```

| Field | Meaning |
|---|---|
| `worker_problem` | the reason why the recorder is not measuring at the moment, or `null` |
| `metrics_address`, `is_serving_metrics` | the address of [GET /metrics](#get-metrics) or `null`, and `true` if the recorder can use this address at present |
| `measured_until_unix_seconds` | the end of the latest measured minute, or `null` until the first minute has ended |
| `interval_seconds` | the configured time between two pings to the target, which the recorder usually [extends on battery power](configuration.md#interval) |
| `route_interval_seconds` | the time between two pings to the same router along the path to the target, or `null` if the recorder does not measure the routers |
| `last_minute` | the [statistics](json.md#the-statistics-of-pings) of the latest minute, or `null` until the recorder has measured the target for a minute |
| `active_alerts` | the alerts whose pattern matches at present, with the end of the minute that triggered them in `raised_at_unix_seconds` |
| `last_wake` | the end and the duration of the last sleep of at least 15 seconds since the start of the recorder, or `null` |
| `network` | the current connection to the internet as a text for people, and the time since which it exists, or `null` until the recorder has determined it |
| `link` | the connection to the router during the latest minute with the fields of [`deriba link`](json.md#deriba-link), or `null` if it is unknown |
| `daemon_version`, `worker_version` | the versions of the recorder and of its process that sends the pings. After an update, the versions change when you restart the recorder. |

## POST /v1/reload

The recorder loads the configuration file again and continues to measure the unchanged targets without a gap. If the host, the probe or another setting that affects the measurement of a target has changed, the recorder discards the latest minute, the counters and the active alerts of this target. The response describes the new configuration:

```json
{
  "reloaded": true,
  "configuration_path": "/Users/me/.config/deriba/config",
  "measured_target_count": 2,
  "probe_count": 1,
  "warnings": [],
  "added_target_identifiers": ["Internet.Google"],
  "removed_target_identifiers": []
}
```

`warnings` contains the settings that Deriba ignores or cannot verify. If the new configuration contains errors, the recorder continues to use the previous one and returns the status 422:

```json
{"error_message": "/Users/me/.config/deriba/config:12: unknown probe \"Nope\". Run `deriba probes` to see the available probes. The recorder continues to use the previous configuration"}
```

## POST /v1/alerts/test

The recorder sends a test message to the recipients of the alert in the request, or of all alerts if the body is empty:

```json
{"alert_name": "packetloss"}
```

The recorder makes at most 8 deliveries at the same time, which can last up to 60 seconds each, and returns the results after the last one:

```json
{"deliveries": [
  {"alert_name": "packetloss", "target_identifier": "Internet.Cloudflare", "recipient": "notification",
   "recipient_kind": "desktop_notification", "succeeded": true, "error_message": null,
   "duration_milliseconds": 85},
  {"alert_name": "packetloss", "target_identifier": "Internet.Cloudflare", "recipient": "oncall@example.org",
   "recipient_kind": "email", "succeeded": false,
   "error_message": "the program /usr/sbin/sendmail ended with the exit status 1. If this computer does not have a configured mail server, set sendmail in *** General *** to the full path of a program such as msmtp",
   "duration_milliseconds": 40}
]}
```

`recipient_kind` is `desktop_notification`, `email` or `program`. `target_identifier` is the first target that uses the alert, or the target whose `alertee` setting contains the recipient. The status is 404 if the alert does not exist, 422 if none of the targets uses the alert, and 400 if the body is invalid:

```json
{"error_message": "unknown alert \"packetlos\". The available alerts are \"packetloss\" and \"latency\""}
```

## POST /v1/events

Your program can add a note, the results of a load test or a repair to the [events](#events):

```json
{"event_kind": "note", "description": "The technician replaced the modem."}
```

| Field of the request | Value |
|---|---|
| `event_kind` | `note`, `load_test` or `repair` |
| `description` | a line of 1 to 500 characters |
| `details` | an optional object with up to 16 additional fields. Their values are numbers, booleans, `null` or texts of up to 500 characters, and their names begin with a letter and consist of at most 64 lowercase letters, digits and underscores. |

The response contains the recorded event:

```json
{"event": {"event_number": 1700002400123, "occurred_at_unix_seconds": 1700002400,
           "occurred_at_iso8601": "2023-11-14T22:53:20Z", "event_kind": "note",
           "description": "The technician replaced the modem."}}
```

If `event_number` is missing, the event is probably not in the log, for example because the disk is full or responds slowly. Before you repeat the request, check whether `deriba events` lists the event.

## POST /v1/stop

The recorder confirms the request with the status 202, saves its results and then ends:

```json
{"stopping": true, "daemon_process_id": 4242}
```

If your program must not continue before the recorder has ended, wait for the end of the process whose ID is in `daemon_process_id`.

## GET /metrics

Because Prometheus does not support Unix sockets, the recorder also offers this endpoint over TCP if you specify [an address](recorder.md#prometheus). Prometheus can then read the results of the latest minute for all targets:

```
# HELP deriba_median_round_trip_time_seconds Median round-trip time to the target in the latest measured minute, in seconds.
# TYPE deriba_median_round_trip_time_seconds gauge
deriba_median_round_trip_time_seconds{target="Internet.Cloudflare"} 0.01234
# HELP deriba_jitter_seconds Mean difference between two consecutive round-trip times to the target in the latest measured minute, in seconds.
# TYPE deriba_jitter_seconds gauge
deriba_jitter_seconds{target="Internet.Cloudflare"} 0.0008
# HELP deriba_packet_loss_ratio Share of the latest measured minute in which the pings to the target were lost, from 0 to 1.
# TYPE deriba_packet_loss_ratio gauge
deriba_packet_loss_ratio{target="Internet.Cloudflare"} 0.05
# HELP deriba_pings_total Pings to the target since the start of the recorder, including those that could not leave the computer.
# TYPE deriba_pings_total counter
deriba_pings_total{target="Internet.Cloudflare"} 2340
# HELP deriba_pings_lost_total Lost pings to the target since the start of the recorder, including those that could not leave the computer.
# TYPE deriba_pings_lost_total counter
deriba_pings_lost_total{target="Internet.Cloudflare"} 12
# HELP deriba_measured_until_timestamp_seconds Unix time in seconds at the end of the latest measured minute.
# TYPE deriba_measured_until_timestamp_seconds gauge
deriba_measured_until_timestamp_seconds 1700002380
# HELP deriba_alert_active The value is 1 while the alert of the target is active.
# TYPE deriba_alert_active gauge
deriba_alert_active{target="Internet.Cloudflare",alert="packetloss"} 1
```

The recorder omits unknown values and alerts that are not active.

On loopback addresses such as 127.0.0.1, the recorder returns the status 403 unless the `Host` header contains an IP address or `localhost`. This check prevents websites from reading the metrics through your browser.

## Events

With `deriba events`, you can read the log in which the recorder stores up to 8 MB of events. When the log reaches this size, the recorder deletes the oldest events except for the latest 10,000 notes, load tests and repairs.

All events have the fields `event_number`, `occurred_at_unix_seconds`, `occurred_at_iso8601`, `event_kind` and `description`. The numbers increase, although not all numbers exist. Lower numbers are possible only after somebody has restored an older copy of the log. The times can have a different order, because the recorder may record an event more than a minute after it occurred.

| `event_kind` | Occasion | Additional fields |
|---|---|---|
| `daemon_started` | The recorder started. | `configuration_path`, `warnings`, and `previous_stop_was_recorded`, which is `false` after a power failure |
| `daemon_stopped` | The recorder stopped. | `reason`: `stopped` or `internal_error` |
| `worker_exited` | The process that sends the pings failed, and the recorder is starting it again. | `error_message`, `exit_status`, which is `null` if it is unknown, and `reason`: `exited`, `did_not_start`, `did_not_answer`, `did_not_measure` or `answered_with_errors` |
| `configuration_reloaded` | The recorder loaded the configuration file again. | the fields of [POST /v1/reload](#post-v1reload) |
| `configuration_warning` | Deriba ignores a setting or cannot verify it. | |
| `configuration_reload_failed` | The recorder could not load the new configuration and continues to use the previous one. | |
| `storage_failed` | The recorder could not save measurements and will try again. | `error_message` |
| `measuring_failed` | The computer blocked the pings to a target. | `target_identifier` and `error_message` |
| `alert_raised` | With `edgetrigger = yes`, the pattern of an alert began to match. | `target_identifier`, `alert_name`, `recipients` and `recipient_count` |
| `alert_matched` | Without `edgetrigger = yes`, this event occurs every minute while the pattern of the alert matches. | the fields of `alert_raised` |
| `alert_cleared` | The pattern of an alert with `edgetrigger = yes` no longer matches, or a change of the configuration ended an alert. | the fields of `alert_raised`, and in the second case `reason`: `removed_from_configuration` or `target_changed` |
| `alert_tested` | The recorder sent a test message, or its delivery failed. | the fields of [POST /v1/alerts/test](#post-v1alertstest) except for `duration_milliseconds` |
| `notification_failed` | The recorder could not send a message about an alert. | `alert_name`, `target_identifier`, `recipient` and `notification_count`, the number of alerts in the message |
| `computer_woke` | The computer woke after at least 15 seconds of sleep. | `slept_seconds` |
| `network_changed` | The computer connected to the internet over another network interface or router, or received another IP address. | `previous_network` and `network`, as texts for people |
| `vpn_connected`, `vpn_disconnected` | Packets to the internet began or ceased to pass through a VPN. | `tunnel_interface_names`, `network`, and `previous_network`, which is `null` if this text did not change |
| `wifi_roamed`, `wifi_channel_changed` | The Wi-Fi connection changed to another access point of the same network, or to another channel. | `interface_name`, `network_name`, `previous_access_point`, `access_point`, `previous_channel`, `channel` and `signal_dbm` |
| `load_test` | Deriba measured the connection under full load. | `started_at_unix_seconds` and the results of the [load test](json.md#the-load-test) |
| `note` | The user added a note, for example with `deriba note`. | |
| `repair` | Deriba ended or undid a repair. | `started_at_unix_seconds`, `ended_at_unix_seconds`, and the fields `repair`, `state`, `reason`, `origin` and `record_id` of [`deriba log`](json.md#deriba-log) |
| `alerts_not_evaluated` | The recorder could not compare the patterns of the alerts with the latest minute. | |
| `alert_state_not_restored`, `alert_state_not_saved` | The recorder could not read the active alerts after a restart, or could not save them. | |
| `events_not_written` | Events are missing, because the recorder could not write to the log. | `unwritten_event_count` |
