---
title: JSON output
summary: The fields of all JSON documents that the commands print for your own programs, with their meanings and units.
section: Reference
order: 21
---

With `--json`, most commands print their results as a JSON document for your own programs. The documents of `deriba status` and `deriba reload` are the responses of the recorder, the background program that measures your connection. You can find their fields in [Local API](api.md).

## Fields and values

- The names of the fields contain the unit of the number, as in `median_milliseconds`. Times are Unix seconds. Fields that end in `_iso8601` contain the same time as text.
- Unknown numbers are `null` and never 0, while lists without entries are `[]` and never `null`.
- The wording of texts such as `summary`, `explanation`, `advice`, `description`, `message` and `problem` may change, because Deriba writes them for people. Evaluate fields with fixed values in your program, such as `location`, `cause`, `severity`, `state` and `kind`.
- Later versions may add fields and values. Your program should ignore unknown fields and accept unknown values.
- If a command cannot print a document, it writes the reason to standard error and returns the [exit status](commands.md#exit-status) 1 or 2.

These fields appear in more than one document:

| Field | Meaning |
|---|---|
| `address` | the IP address to which the latest ping was sent, or `null` if it is unknown |
| `ip_version` | 4 or 6 if the target is always measured over this IP version, otherwise `null` |
| `interval_seconds` | the time between two pings to the target |
| `addresses` | the IP addresses from which the router at a hop responded. The list is empty without a response and has more than one entry if routers share the traffic. |
| `destination_hop_number` | the hop number of the target, or `null` if the route is not measured or its end is unknown |
| `measured_since_unix_seconds` | the start of the measurement if you added the target or changed its host, probe or settings within the time window, otherwise `null`. Deriba omits the pings before a change. |
| `signal_strength` | `weak` below -70 dBm or less than 15 dB above the noise, otherwise `strong` from -60 dBm and `moderate` below this value, or `null` without a Wi-Fi signal |
| `tunnel_interface_names` | the interfaces of a VPN through which packets to the internet leave the computer |
| `notes` | facts that can affect the results, such as an active VPN |
| `problem` | why the measurements of the target or the router are not available, or an empty text |

## The card

`deriba --json` checks your internet connection and prints the card, a description of the current problem with at most one repair. The Mac app displays the same texts.

```json
{
  "action": {
    "label": "Change the DNS server",
    "needs_helper": false,
    "repair": "change_name_server"
  },
  "advice": "",
  "copy": null,
  "headline": "Your Mac cannot reach websites because the DNS server is not responding.",
  "is_broken": true,
  "question": null,
  "repaired_today": [],
  "result": "",
  "risk": "Until your DNS server responds again, Cloudflare or Quad9 receives the names of the websites that you open. Internal servers may be unreachable.",
  "state": "open",
  "tip": "",
  "tip_kind": "",
  "undo": null,
  "why": [
    "The router 192.168.1.1 responds to pings.",
    "The DNS server 192.168.1.1 is not responding."
  ]
}
```

| Field | Meaning |
|---|---|
| `state` | `quiet` without a problem, `open` with a problem, or `working` during a repair. For 10 minutes, the state is `done` after a successful repair, or `undone` after the repair was undone. If the problem persists, it remains `open`. |
| `headline` | the problem, the repair in progress, or the statement that your internet connection is working |
| `is_broken` | `true` if your internet connection has a problem, otherwise `false`, for example if only individual targets are unreachable or the Mac blocks the pings of Deriba |
| `action` | the recommended repair, or `null`. `deriba fix REPAIR` accepts the value of `repair` as REPAIR. If `needs_helper` is `true`, the user must first install [the helper](repairs.md#the-helper). |
| `label` | the text of the button in the Mac app |
| `risk` | the possible consequences of the recommended repair, or an empty text |
| `advice` | what the user can do if Deriba cannot repair the problem, the note that Deriba requires more measurements, or an empty text |
| `copy` | a `text` that the user can send to another person, such as the report for the internet provider, or `null` |
| `result` | the outcome of a repair during the last 10 minutes, the setting that the user has to restore manually, or an empty text |
| `undo` | the repair that `deriba undo RECORD` can undo, with the value of `record_id` as RECORD, or `null` |
| `question` | a question in `text`, or `null`. To answer it, run `deriba answer QUESTION yes` or `deriba answer QUESTION no` with the value of `about` as QUESTION. |
| `tip` | an additional hint, such as an instruction that the user can enter, or an empty text |
| `tip_kind` | `connect` if neither Claude nor ChatGPT is connected, `limit` if the costs have reached the monthly limit, `key` if the API key is invalid, `settings` if the file with the key is damaged, `license` if the feature requires the full version, otherwise an empty text |
| `why` | the technical reasons for the headline, with one sentence per entry |
| `repaired_today` | the other successful repairs since midnight with their start times, beginning with the latest |

`about` is the action for which Deriba asks for permission:

| `about` | Action |
|---|---|
| `recorder` | start the recorder, which is not running |
| `harmless` | restart Wi-Fi, request a new IP address and clear the DNS cache automatically |
| `continue` | end the pause of the automatic repairs |
| the name of a repair, such as `change_name_server` | make this repair automatically in the future |
| `offer_`, followed by the name of a repair | offer this repair again, which the user has prohibited |

`deriba ask TEXT --json` prints the same document with the answer in `headline`. During a repair, `deriba fix --json` and `deriba undo --json` print the document as one line per step, with the result in the last line:

```json
{
  "action": null,
  "advice": "",
  "copy": null,
  "headline": "The DNS server was not responding.",
  "is_broken": false,
  "question": null,
  "repaired_today": [
    {
      "text": "Deriba restarted Wi-Fi. The connection returned after 14 seconds.",
      "unix_seconds": 1798354400
    }
  ],
  "result": "Your Mac can reach websites again. Deriba will restore your previous DNS server as soon as it responds.",
  "risk": "",
  "state": "done",
  "tip": "",
  "tip_kind": "",
  "undo": {
    "label": "Undo",
    "record_id": "20261227T080000-change_name_server"
  },
  "why": []
}
```

## `deriba llm`

```json
{
  "model": "claude-opus-5-6",
  "monthly_limit_dollars": 5,
  "service": "claude",
  "company_service": "",
  "spent_dollars": 0.128
}
```

| Field | Meaning |
|---|---|
| `service` | `claude` or `chatgpt` if you connected this service with your own API key, otherwise an empty text |
| `model` | the model that answers your questions with this key, or an empty text |
| `company_service` | `claude` or `chatgpt` if your company provides an API key, otherwise an empty text. Deriba asks this service before the one with your own key. |
| `spent_dollars` | the estimated costs of your own key during the current month |
| `monthly_limit_dollars` | the costs per month at which Deriba stops using your own key |

## `deriba connect`

```json
{
  "company": "Example",
  "last_contact_unix_seconds": 1798358400
}
```

`last_contact_unix_seconds` is the time at which the recorder last contacted the server of the company. If the computer is not connected to a company, this value is `null` and `company` is an empty text.

## `deriba license`

```json
{
  "email": "",
  "locked": ["history", "report", "automatic", "box"],
  "state": "expired",
  "trial_ends_unix_seconds": 1799568000
}
```

| Field | Meaning |
|---|---|
| `state` | `trial` until 14 days after the first start, `expired` after the trial, `licensed` with a license key, `company` while the computer is connected to a company, or `unlimited` if this build of Deriba does not require a license |
| `trial_ends_unix_seconds` | the end of the trial in the states `trial` and `expired`, or 0 in the other states and before the trial has begun |
| `email` | the e-mail address of the buyer in the state `licensed`, or an empty text in the other states and if the license file is damaged |
| `locked` | the features that require the full version in the state `expired`: `history` for measurements older than 24 hours in the app, `report` for the report to the internet provider, `automatic` for automatic repairs and `box` for questions in your own words |

## `deriba log`

Deriba lists the latest 200 repairs, beginning with the most recent one:

```json
{
  "repairs": [
    {
      "can_be_undone": true,
      "origin": "asked",
      "reason": "",
      "record_id": "20261227T080000-change_name_server",
      "repair": "change_name_server",
      "seconds": 4,
      "started_unix_seconds": 1798358400,
      "state": "done",
      "text": "Deriba changed the DNS server. Your Mac can reach websites again. Deriba will restore your previous DNS server as soon as it responds."
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `repair` | the name of the repair, as in `deriba fix REPAIR` |
| `record_id` | the identifier of the repair, which `deriba undo RECORD` accepts as RECORD |
| `can_be_undone` | `true` if the repair is in effect and changed a setting that Deriba can restore |
| `origin` | `asked` if the user started the repair, `alone` if Deriba made it automatically, or `company` if an administrator started it from the dashboard |
| `started_unix_seconds`, `seconds` | the start of the repair and its duration, which is 0 until the repair has ended. In the state `undone`, the duration extends until the repair was undone. |
| `state` | `working` while Deriba makes, checks or undoes the repair, `done` after a success, `not_done` if the repair did not solve the problem, or `undone` |

`reason` is an empty text or one of these values:

| `reason` | Meaning |
|---|---|
| `did_not_help` | The problem persisted for a minute after the repair, and Deriba restored the previous settings. |
| `failed` | macOS reported an error during the repair. |
| `interrupted` | The program that made the repair ended too early. In the state `done`, the change had already solved the problem and remains in effect. |
| `stays` | Wi-Fi remains turned on, although the connection did not return within a minute, for example because the user has to select a network. |
| `asked` | The user undid the repair. If `origin` is `company`, an administrator may also have undone it. |
| `old_way_works` | Deriba ended a temporary repair, because the previous setting is working again. |
| `other_network` | Deriba ended a temporary repair, because the computer connected to another network. |
| `not_restored` | Deriba repeatedly failed to restore the previous setting, which the user has to restore manually. |

## The statistics of pings

Deriba summarizes the pings to targets and routers with the same fields in all documents. The DNS queries, TCP connections and web requests of the probes DNS, TCPPing and Curl also count as pings.

| Field | Meaning |
|---|---|
| `sent` | the number of pings that left the computer |
| `lost` | the number of these pings that did not receive a response |
| `not_sent` | the number of pings that could not leave the computer, for example without a network connection |
| `measured_seconds` | the time that the pings cover, which is the sum of the intervals between them |
| `loss_percent` | the percentage of this time that is covered by lost or unsent pings, or `null` without pings |
| `reason` | the most frequent [reason](#reasons) for the lost and unsent pings, or `null` if all pings received a response |
| `median_milliseconds`, `fastest_milliseconds`, `slowest_milliseconds` | the median, the shortest and the longest round-trip time, or `null` without a response |
| `jitter_milliseconds` | the average difference between consecutive round-trip times, or `null` with fewer than two responses, for example for targets with one ping per minute |
| `distribution_milliseconds` | the medians of 20 equal parts of the sorted round-trip times, or an empty list without a response. For fewer than 20 responses, `deriba live` prints the sorted round-trip times instead. |

If `sent` and `not_sent` are 0, the target was not measured. For periods longer than a minute, Deriba calculates the statistics from those of the individual minutes, which makes the median approximate. Measurements older than 90 days, or 30 days for routers, are only available as statistics per hour.

## `deriba events`

```json
{
  "events": [
    {"description": "The technician replaced the modem.", "event_kind": "note",
     "event_number": 1797778557123, "occurred_at_iso8601": "2026-12-20T14:55:57Z",
     "occurred_at_unix_seconds": 1797778557}
  ],
  "last_event_number": 1797778557123
}
```

Deriba lists the events of the last 24 hours, or of the period that you select with `--last`. You can find the kinds of events and their additional fields in [Local API](api.md#events). With `--follow`, the command prints one event per line and continues with new events.

If your program reads the events repeatedly, pass the number of the last event that it has read to `--after`:

```json
{
  "events": [
    {"description": "The recorder stopped.", "event_kind": "daemon_stopped",
     "event_number": 1797778601250, "occurred_at_iso8601": "2026-12-20T14:56:41Z",
     "occurred_at_unix_seconds": 1797778601, "reason": "stopped"}
  ],
  "events_are_missing": false,
  "last_event_number": 1797778601250
}
```

`last_event_number` is the highest number in the log, even if `--kind` or `--target` excludes the event, or `null` if the log is empty. `events_are_missing`, which is present only with `--after`, is `true` if the recorder has already deleted events after your number. If the log does not contain your number, the value is also `true`, and Deriba lists all events. With `--follow`, this line marks the gap:

```json
{"events_are_missing": true}
```

Always store the number of the last event that your program has read, even if this number is lower than the previous one. The recorder can assign lower numbers after somebody has restored an older copy of the log.

## `deriba records`

Use `deriba records` to copy your measurements to another system. The command prints one record per line, beginning with the oldest. Copy the records at least once a week, because the recorder deletes them after about 7 days.

| `kind` | Time of the record |
|---|---|
| `minute` | after each minute in which the computer was awake |
| `silence` | after a [silence](#silences), and also one minute after its start if the target is still not responding |
| `route` | after a change of the route to a target |
| `pause` | after the computer was asleep or the recorder was stopped for at least 10 seconds |
| `clock_set_back` | after the clock was set back by at least one minute |
| `network` | after a change of the connection between the computer and the internet, and when the recorder determines this connection for the first time |
| `targets` | when the recorder starts, and after it has loaded a configuration in which the targets or their probes have changed |
| `file_started` | at the beginning of every hour, as the first record of a new file |

`deriba records --after NUMBER` continues after the record with this `record_number`, and `--after 0` prints all records. The line `{"records_are_missing":true}` marks a gap if the recorder has already deleted later records. If the files do not contain your number, Deriba prints this line and then all records, whose numbers can be lower than yours. Always store the last number together with the last `computer_id` from the records of the kind `file_started`.

### Two records of the same minute or silence

Later records can replace earlier ones with the same `computer_id`:

- Records with the same `start_unix_seconds` describe the same minute. For each target, use the values with more `measured_seconds`, or the later values if both are equal. If a record of the kind `clock_set_back` is between the two records, use the later values unless their `measured_seconds` is 0.
- Records with the same `target_identifier` and `started_unix_seconds` describe the same silence. Use the record with the later `ended_unix_seconds`, which is `null` until the silence has ended.

### Minutes

```json
{
  "record_number": 1797919321498,
  "kind": "minute",
  "start_unix_seconds": 1797919260,
  "link": {
    "interface_name": "en0",
    "tunnel_interface_names": [],
    "received_bits_per_second": 420000,
    "sent_bits_per_second": 61000,
    "wifi": {
      "network_name": "Home",
      "access_point": "aa:bb:cc:dd:ee:ff",
      "channel": 36,
      "band_gigahertz": 5,
      "channel_width_megahertz": 80,
      "signal_dbm": -58,
      "noise_dbm": -94,
      "transmit_rate_megabits_per_second": 866,
      "phy_mode": "802.11ac"
    }
  },
  "targets": [
    {
      "target_identifier": "Office.VPN",
      "address": "10.20.0.5",
      "sent": 60,
      "lost": 3,
      "not_sent": 0,
      "measured_seconds": 60,
      "loss_percent": 5,
      "reason": "no_answer",
      "median_milliseconds": 14.1,
      "jitter_milliseconds": 0.8,
      "fastest_milliseconds": 12.9,
      "slowest_milliseconds": 31.2,
      "distribution_milliseconds": [
        12.9, 13.1, 13.3, 13.4, 13.6, 13.7, 13.8, 13.9, 14, 14.1,
        14.1, 14.2, 14.4, 14.5, 14.8, 15.2, 15.9, 17.3, 21.8, 31.2
      ],
      "message": null,
      "destination_hop_number": 9,
      "routers": [
        {
          "hop_number": 1,
          "addresses": ["192.168.1.1"],
          "sent": 12,
          "lost": 0,
          "not_sent": 0,
          "median_milliseconds": 2.1
        }
      ]
    }
  ]
}
```

`link` has the fields of [`deriba link`](#deriba-link), or is `null` if the recorder could not examine the network connection. `routers` contains the routers along the path to the target, and `message` is the latest error message of the lost pings, or `null`. The other fields of the targets are [the statistics of the pings](#the-statistics-of-pings).

`measured_seconds` can exceed 60, because the last ping of a minute covers the time until the next ping. The recorder does not count pings that were lost immediately before or after the computer was asleep, since the network is often unavailable at these times.

### Silences

Silences are periods in which a target did not respond to at least three consecutive pings:

```json
{
  "record_number": 1797919423140,
  "kind": "silence",
  "target_identifier": "Office.VPN",
  "host": "vpn.example.com",
  "address": "10.20.0.5",
  "started_unix_seconds": 1797919382.104,
  "ended_unix_seconds": 1797919423.107,
  "ended_by": "answer",
  "lost_pings": 41,
  "reason": "no_answer",
  "message": null,
  "network": {
    "is_connected": true,
    "interface_name": "en0",
    "is_wifi": true,
    "gateway_addresses": ["192.168.1.1"],
    "tunnel_interface_names": [],
    "description": "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1"
  },
  "follows_network_loss": false
}
```

`lost_pings` includes the pings that could not leave the computer. `follows_network_loss` is `true` if the computer lost its network connection immediately before the silence, which can indicate a restart of the router. While the silence continues, `ended_unix_seconds` and `ended_by` are `null`. Otherwise, `ended_by` is one of these values:

| `ended_by` | End of the silence |
|---|---|
| `answer` | The target responded again. |
| `sleep` | The computer fell asleep. |
| `network_change` | The computer connected to another network, or lost or regained its connection. |
| `clock_change` | The clock was set back. |
| `blocked` | The computer no longer permitted the pings. |
| `stop` | The recorder stopped, or the configuration of the target changed. |

### Reasons

| `reason` | Meaning |
|---|---|
| `no_answer` | The target did not respond before the time limit of the probe. |
| `refused` | The server refused the connection. |
| `wrong_answer` | The server returned an error or a response without the expected text. |
| `failed` | Another error occurred, which you can find in `message`. |
| `no_address` | Deriba could not determine the IP address of the host. |
| `no_route` | The computer did not have a route to the IP address, for example without a network connection. |
| `send_failed` | The network interface did not accept the ping. |
| `blocked` | The computer did not permit the ping, for example because of a missing permission. Deriba does not count these pings. |

### Routes

```json
{
  "record_number": 1797919321499,
  "kind": "route",
  "unix_seconds": 1797919260,
  "target_identifier": "Office.VPN",
  "destination_hop_number": 4,
  "hops": [
    {"hop_number": 1, "addresses": ["192.168.1.1"]},
    {"hop_number": 2, "addresses": []},
    {"hop_number": 3, "addresses": ["10.20.0.1", "10.20.0.2"]}
  ]
}
```

The route is valid from `unix_seconds` until the next record of this kind for the same target. `hops` contains the routers before the target, with empty `addresses` if they have never responded. `destination_hop_number` is `null` until the target has responded.

### The other records

During a pause, the recorder did not measure the connection. `cause` is `stop` if the recorder was not running, or `sleep` if the computer was asleep or its clock was set forward:

```json
{
  "record_number": 1797923105310,
  "kind": "pause",
  "started_unix_seconds": 1797919512.48,
  "ended_unix_seconds": 1797923100.21,
  "cause": "sleep"
}
```

After the clock was set back, the times in earlier records can be later than `to_unix_seconds`, the time of the corrected clock:

```json
{
  "record_number": 1797923105311,
  "kind": "clock_set_back",
  "from_unix_seconds": 1797923105.31,
  "to_unix_seconds": 1797919505.31
}
```

`is_connected` is `false` if the computer does not have a route to the internet, and `interface_name` and `is_wifi` are `null` if they are unknown:

```json
{
  "record_number": 1797923102410,
  "kind": "network",
  "unix_seconds": 1797923101.3,
  "network": {
    "is_connected": true,
    "interface_name": "en0",
    "is_wifi": true,
    "gateway_addresses": ["192.168.1.1"],
    "tunnel_interface_names": [],
    "description": "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1"
  }
}
```

The recorder measures these targets until the next record of the kind `targets`. If `host`, `probe_type`, `ip_version` or `settings` of a target has changed, do not compare its results with the earlier ones. `route_interval_seconds` is `null` if the recorder does not measure the route:

```json
{
  "record_number": 1797923400020,
  "kind": "targets",
  "unix_seconds": 1797923400.02,
  "targets": [
    {
      "target_identifier": "Office.VPN",
      "title": "VPN",
      "host": "vpn.example.com",
      "probe_type": "Traceroute",
      "ip_version": 4,
      "interval_seconds": 1,
      "route_interval_seconds": 5,
      "settings": {"packetsize": "56", "tos": "0"}
    }
  ]
}
```

The first record of a file repeats the current targets, network and silences:

```json
{
  "record_number": 1797919200200,
  "kind": "file_started",
  "format": 1,
  "unix_seconds": 1797919200.2,
  "previous_record_number": 1797919191873,
  "computer_id": "K7Q2V9M4X1C8T5N3R6W2Y4Z7AB",
  "retro_version": "1.0.0",
  "operating_system": "darwin",
  "utc_offset_seconds": 10800,
  "targets": [
    {
      "target_identifier": "Office.VPN",
      "title": "VPN",
      "host": "vpn.example.com",
      "probe_type": "Traceroute",
      "ip_version": 4,
      "interval_seconds": 1,
      "route_interval_seconds": 5,
      "settings": {"packetsize": "56", "tos": "0"}
    }
  ],
  "network": {
    "is_connected": true,
    "interface_name": "en0",
    "is_wifi": true,
    "gateway_addresses": ["192.168.1.1"],
    "tunnel_interface_names": [],
    "description": "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1"
  },
  "silences": [
    {"target_identifier": "Office.VPN", "started_unix_seconds": 1797919082.51}
  ]
}
```

| Field | Meaning |
|---|---|
| `format` | the version of the format. The number increases if programs for the previous format would misinterpret the records. |
| `previous_record_number` | the number of the last record before this file, or 0 in the first file |
| `computer_id` | an identifier of the data directory. If you copy this directory to a container or clone a virtual machine, delete `computer.json` in the copy, because both recorders would otherwise use the same identifier. |
| `retro_version` | the version of Deriba that created the file |
| `utc_offset_seconds` | the seconds by which the local time of the computer is ahead of UTC, or a negative number if it is behind |
| `targets`, `network` | an empty list and `null` until the recorder has determined the targets and the network |
| `silences` | the silences that have not ended |

### The time that the log no longer contains

If the recorder deleted records before your program read them, you can fill the gap with the results of other commands. Select time windows of at most 1,000 minutes that start at a full minute, because Deriba otherwise summarizes more than one minute in a row.

| Command | Data |
|---|---|
| `deriba export TARGET --format json` | statistics per minute for a target, for up to 90 days |
| `deriba export TARGET --hop N --format json` | statistics per minute for the router at hop N, for up to 30 days |
| `deriba hops TARGET --json` | changes to the route to a target |
| `deriba link --json` | the traffic and the Wi-Fi signal of the computer |
| `deriba outages --json` | the outages of about five years |

### Personal data in the records and the events

Before you transmit records or events to another system, remove the fields with personal data that this system does not require:

| Data | Fields |
|---|---|
| Location of the computer | `network_name`, `access_point`, `gateway_addresses` and the `addresses` of the routers |
| IP address of the computer | `description`, `network` and `previous_network` |
| Measured servers and websites | `target_identifier`, `title`, `host`, `address` and `settings` |
| Working hours of the user | the times of pauses, of changes of the network, and of starts and stops of the recorder |
| Names and e-mail addresses | `configuration_path`, `recipients` and the texts of notes |

## `deriba diagnose`

```json
{
  "advice": ["Move the computer closer to the router or Wi-Fi access point, or remove obstacles between them."],
  "cause": "wifi_signal",
  "explanation": [
    "The router responds slowly (85.0 ms instead of the usual 3.00 ms).",
    "The computer is connected to the router over Wi-Fi (en0). The signal is weak (-78 dBm).",
    "The targets on the internet have the same problem, because their pings also pass through the router."
  ],
  "link": {
    "gateway_addresses": ["192.168.1.1"],
    "has_tunnel": false,
    "interface_name": "en0",
    "is_connected": true,
    "is_wifi": true,
    "noise_dbm": -94,
    "received_bits_per_second": null,
    "sent_bits_per_second": null,
    "signal_dbm": -78,
    "signal_strength": "weak",
    "tunnel_interface_names": []
  },
  "location": "wifi",
  "marks": [],
  "observations": [],
  "severity": "degraded",
  "summary": "The problem is in your Wi-Fi connection.",
  "targets": [
    {
      "target_identifier": "Local.Router",
      "probe_name": "ICMP",
      "host": "_gateway",
      "address": "192.168.1.1",
      "layer": "router",
      "ip_version": 4,
      "state": "slow",
      "sent": 300,
      "lost": 0,
      "not_sent": 0,
      "measured_seconds": 300,
      "loss_percent": 0,
      "reason": null,
      "median_milliseconds": 85,
      "jitter_milliseconds": 14.2,
      "fastest_milliseconds": 41,
      "slowest_milliseconds": 212,
      "usual_median_milliseconds": 3,
      "problem": ""
    }
  ],
  "window_end_unix_seconds": 1797780060,
  "window_start_unix_seconds": 1797779760
}
```

If your program displays only the current state of the connection, `severity` and the sentence in `summary` are sufficient:

| `severity` | Meaning |
|---|---|
| `ok` | The connection is working. |
| `degraded` | The connection is slow or loses packets. |
| `down` | The computer cannot reach the internet. |
| `unknown` | Deriba does not have enough measurements of the time window. |

`location` is the part of the connection that has the problem, and `cause` is more specific:

| `cause` | `location` | Meaning |
|---|---|---|
| `none` | `ok` | The connection is working. |
| `not_measured` | `not_measured` | The time window does not contain enough measurements. |
| `pings_blocked` | `not_measured` | The computer blocks the pings to the internet or to all targets, for example with a firewall. |
| `no_network` | `not_connected` | The computer is not connected to a network. |
| `wifi_signal` | `wifi` | The Wi-Fi signal is weak or close to the noise, and pings to the router are slow or lost. |
| `wifi` | `wifi` | Pings to the router are slow or lost over Wi-Fi, although the signal is sufficient or unknown. |
| `cable` | `local_network` | The computer uses a cable, and pings to the router are slow or lost. |
| `first_hop` | `local_network` | Pings to the router are slow or lost, and Deriba does not know whether the computer uses Wi-Fi. |
| `router` | `local_network` | Other devices in the local network respond, while pings to the router are slow or lost. |
| `name_server` | `name_resolution` | The DNS server does not return IP addresses for the names of the targets. |
| `ipv4`, `ipv6` | `ipv4`, `ipv6` | Only the targets of this IP version have a problem. |
| `target` | `destination` | Individual targets have a problem, while the others respond normally. |
| `traffic` | `load` | The traffic of the computer itself uses most of the capacity of the connection. |
| `slow_vpn` | `vpn_or_provider` | The round-trip times increased when the VPN connected. |
| `vpn_or_provider` | `vpn_or_provider` | The problem is between the router and the internet, in the active VPN or in the network of the internet provider. |
| `provider` | `provider` | The problem is between the router and the internet, and the computer does not use a VPN. |
| `local_device` | `unknown_location` | Another device in the local network, such as a modem, failed at the same time as the internet connection. |
| `router_hidden_by_vpn` | `unknown_location` | The active VPN probably blocks the pings to the router. |
| `router_silent` | `unknown_location` | The router is not responding, but some routers ignore pings. |
| `router_uncertain` | `unknown_location` | The router also loses pings, but Deriba cannot determine whether it causes the problem. |
| `router_not_measured` | `unknown_location` | The configuration does not contain the router as a target, or the recorder has not measured it long enough. |
| `only_target` | `unknown_location` | Only one target on the internet has enough measurements. |
| `no_internet_target` | `unknown_location` | The router does not respond, and the recorder did not measure a target on the internet. |
| `scattered_loss` | `unknown_location` | The targets lost pings at different times. |
| `network_change` | `unknown_location` | The computer connected to another network when the problem began. |
| `router_restart` | `unknown_location`, `wifi`, `local_network` | The router may have restarted when the problem began. |
| `device_restart` | `unknown_location` | Another device in the local network, such as a modem, may have restarted when the problem began. |

During an outage, Deriba calculates the `state` of the targets only from the measurements since the beginning of the outage. After its end, the outage does not affect `state`.

| Field | Meaning |
|---|---|
| `explanation` | the measurements that support the result, with one sentence per entry |
| `advice` | recommendations for the user |
| `observations` | facts that do not affect the result, such as a weak Wi-Fi signal while the connection is working |
| `targets` | all measured targets with their [statistics](#the-statistics-of-pings) in the time window |
| `layer` | the location of the target: `router`, `local_network`, `internet` or `this_computer` |
| `state` | `lossy` from a packet loss of 5% and `down` from 95%, both with at least two lost pings, `slow` if the median is at least twice as high as usual and at least 20 ms higher, `unknown` with too few pings, otherwise `ok` |
| `usual_median_milliseconds` | the median round-trip time during the 7 days before the time window in the same network, or `null` if fewer than 6 hours were measured |
| `link` | the connection between the computer and the router, with the averages of the traffic, the signal and the noise |
| `is_connected` | `false` if the computer did not have a route to the internet, or `true` if it had one or if this is unknown |
| `has_tunnel` | `true` if packets to the internet passed through a VPN for at least half of the time window |

## `deriba outages`

```json
{
  "down_seconds": 1500.4,
  "incidents": [
    {
      "start_unix_seconds": 1797723312.1,
      "end_unix_seconds": 1797724812.5,
      "duration_seconds": 1500.4,
      "kind": "outage",
      "is_ongoing": false,
      "down_seconds": 1500.4,
      "loss_percent": 100,
      "reason": "no_answer",
      "outages": [
        {"start_unix_seconds": 1797723312.1, "end_unix_seconds": 1797724812.5, "duration_seconds": 1500.4}
      ],
      "location": "provider",
      "cause": "provider",
      "summary": "The problem is in the network of your internet provider (ISP).",
      "explanation": [
        "Your local network is working, because the router responds normally.",
        "Internet.A and Internet.B are not responding.",
        "Therefore, the problem is between your router and the internet."
      ],
      "link": {
        "gateway_addresses": ["192.168.1.1"],
        "has_tunnel": false,
        "interface_name": "en0",
        "is_connected": true,
        "is_wifi": true,
        "noise_dbm": -94,
        "received_bits_per_second": 0,
        "sent_bits_per_second": 4100,
        "signal_dbm": -52,
        "signal_strength": "strong",
        "tunnel_interface_names": []
      },
      "marks": [],
      "targets": [
        {"target_identifier": "Local.Router", "layer": "router", "state": "ok",
         "loss_percent": 0, "reason": null, "median_milliseconds": 3, "usual_median_milliseconds": 3},
        {"target_identifier": "Internet.A", "layer": "internet", "state": "down",
         "loss_percent": 100, "reason": "no_answer", "median_milliseconds": null, "usual_median_milliseconds": 12.5}
      ]
    }
  ],
  "measured_seconds": 86400,
  "only_hours_until_unix_seconds": null,
  "targets": [
    {"target_identifier": "Local.Router", "probe_name": "ICMP", "host": "_gateway",
     "layer": "router", "ip_version": 4, "problem": ""}
  ],
  "window_end_unix_seconds": 1797780060,
  "window_start_unix_seconds": 1797693660
}
```

`incidents` contains the periods in which your internet connection had a problem. If the location of the problem changes during an outage, Deriba divides the outage into periods with different values of `location`.

| Field | Meaning |
|---|---|
| `kind` | `outage` if none of the targets on the internet responded during at least a part of the period, `packet_loss` if more than half of these targets lost at least 5% of their pings, or `not_connected` if the computer was not connected to a network |
| `outages` | the exact times at which none of the targets on the internet responded, or an empty list for the other two kinds |
| `down_seconds` | the total duration of these outages in the period or, at the top level of the document, in the time window |
| `loss_percent` | the average packet loss of the targets on the internet, or `null` if it is unknown |
| `reason` | the most frequent [reason](#reasons) for the lost pings, or `null` |
| `is_ongoing` | `true` if the problem has not ended. Current problems appear about a minute after they began. |
| `location`, `cause`, `link`, `targets` | the results of the diagnosis, with the fields of [`deriba diagnose`](#deriba-diagnose). `location` is never `ok` or `not_measured`. |
| `measured_seconds` | the time during which the recorder measured the targets on the internet |
| `only_hours_until_unix_seconds` | the time before which the periods of packet loss consist of whole hours, or `null` if the time window begins later |

## `deriba link`

```json
{
  "history": {
    "end_unix_seconds": 1797780000,
    "resolution_seconds": 300,
    "rows": [
      {"end_unix_seconds": 1797776700, "known_minutes": 5, "noise_dbm": -94,
       "received_bits_per_second": 1000000, "sent_bits_per_second": 250000, "signal_dbm": -51,
       "signal_strength": "strong", "transmit_rate_megabits_per_second": 866, "tunnel_share": 0}
    ],
    "start_unix_seconds": 1797480000
  },
  "history_problem": "",
  "interface_name": "en0",
  "network": "IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1",
  "problems": [],
  "received_bits_per_second": 1250000,
  "sent_bits_per_second": 310000,
  "signal_strength": "strong",
  "tunnel_interface_names": [],
  "wifi": {
    "network_name": "Home",
    "access_point": "aa:bb:cc:dd:ee:ff",
    "channel": 36,
    "band_gigahertz": 5,
    "channel_width_megahertz": 80,
    "signal_dbm": -52,
    "noise_dbm": -94,
    "transmit_rate_megabits_per_second": 866,
    "phy_mode": "802.11ac"
  }
}
```

`history` contains the stored measurements of the last 3 hours, or of the time window that you select. The other fields describe the current connection between the computer and the router.

| Field | Meaning |
|---|---|
| `network` | the network interface and the IP addresses of the computer and the router, as a text for people |
| `received_bits_per_second`, `sent_bits_per_second` | the traffic of all programs on this computer, or `null` if it is unknown |
| `wifi` | the network, the access point, the channel, the signal and the noise, or `null` without a Wi-Fi connection. macOS reveals `network_name` and `access_point` only to programs with permission for Location Services, and both are otherwise `null`. |
| `problems` | why Deriba could not read one or more of these values |
| `resolution_seconds` | the length of the rows, which end at `end_unix_seconds` and contain averages |
| `known_minutes` | the number of minutes in a row for which the recorder could examine the connection |
| `tunnel_share` | the share of a row in which a VPN was active, from 0 to 1 |
| `history_problem` | the reason why `history` is `null`, or an empty text |

`deriba link --follow --json` prints one line per second:

```json
{"interface_name": "en0", "occurred_at_unix_seconds": 1797780060, "received_bits_per_second": 1250000, "sent_bits_per_second": 310000, "signal_dbm": -52, "signal_strength": "strong"}
```

## `deriba load`

```json
{
  "busy_above_bits_per_second": 1000000,
  "findings": [
    "Internet.Cloudflare responded more slowly and lost more pings while the computer sent data. Compared with the idle minutes, the median round-trip time increased from 10.0 ms to 90.0 ms and the packet loss from 0.0% to 20.0%."
  ],
  "targets": [
    {
      "target_identifier": "Internet.Cloudflare",
      "probe_name": "ICMP",
      "host": "1.1.1.1",
      "idle": {"minutes": 96, "median_milliseconds": 10, "loss_percent": 0},
      "receiving": {"minutes": 13, "median_milliseconds": 10, "loss_percent": 0},
      "sending": {"minutes": 11, "median_milliseconds": 90, "loss_percent": 20},
      "receiving_effect": "none",
      "sending_effect": "slower_and_more_loss",
      "minutes_without_link": 0,
      "problem": ""
    }
  ],
  "window_end_unix_seconds": 1797780060,
  "window_start_unix_seconds": 1797772860
}
```

| Field | Meaning |
|---|---|
| `busy_above_bits_per_second` | the traffic below which a minute is idle, which is 1 Mbit/s unless you change it with `--busy-above` |
| `idle` | the number and the results of the minutes in which the traffic was below `busy_above_bits_per_second` in both directions |
| `receiving`, `sending` | the same values for the other minutes, depending on the direction with more traffic |
| `minutes_without_link` | the number of minutes for which the traffic is unknown |
| `findings` | sentences for people about the targets that were affected by the traffic |

In `receiving_effect` and `sending_effect`, Deriba compares the busy minutes with the idle ones:

| Effect | Meaning |
|---|---|
| `slower` | The median round-trip time was at least 1.5 times as long and at least 10 ms longer. |
| `more_loss` | The packet loss was at least 2 percentage points higher, and at least three pings were lost. |
| `slower_and_more_loss` | Both differences reached these limits. |
| `none` | The differences were below these limits. |
| `unknown` | One of the two groups contains fewer than three minutes. |

### The load test

`deriba load --measure --json` transmits data at full speed for about 20 seconds and then prints the results:

```json
{
  "base_round_trip_time_milliseconds": 18,
  "effect": "slower",
  "ended_at_unix_seconds": 1797780082,
  "findings": [
    "The round-trip time increased from 18.0 ms to 120.0 ms under load, which is 6.7 times as long. Therefore, other programs can respond slowly during large uploads and downloads."
  ],
  "interface_name": "en0",
  "loaded_round_trip_time_milliseconds": 120,
  "received_bits_per_second": 94000000,
  "record_problem": "",
  "recorded": true,
  "responsiveness_round_trips_per_minute": 500,
  "sent_bits_per_second": 18500000,
  "started_at_unix_seconds": 1797780060
}
```

| Field | Meaning |
|---|---|
| `received_bits_per_second`, `sent_bits_per_second` | the download speed and the upload speed |
| `base_round_trip_time_milliseconds` | the round-trip time of the idle connection |
| `responsiveness_round_trips_per_minute` | the number of round trips per minute under load, as measured by macOS |
| `loaded_round_trip_time_milliseconds` | the round-trip time under load, which Deriba calculates from `responsiveness_round_trips_per_minute` |
| `effect` | `slower` if the round-trip time under load is at least twice as long and at least 50 ms longer, `none` if the difference is smaller, or `unknown` if one of the two times is `null` |
| `recorded` | `true` if the recorder added the test to the [events](#deriba-events), otherwise `false` with the reason in `record_problem` |

## `deriba report`

```json
{
  "ip_versions": [
    {"ip_version": 4, "target_count": 1, "targets_with_data": 1,
     "median_milliseconds_average": 10, "loss_percent_average": 0.1},
    {"ip_version": 6, "target_count": 1, "targets_with_data": 1,
     "median_milliseconds_average": 30, "loss_percent_average": 40}
  ],
  "targets": [
    {
      "target_identifier": "Internet.Cloudflare",
      "probe_name": "ICMP",
      "host": "1.1.1.1",
      "ip_version": 4,
      "data_file_path": "/Users/me/.local/share/deriba/history/targets/Internet.Cloudflare.history",
      "measured_since_unix_seconds": null,
      "sent": 86012,
      "lost": 86,
      "not_sent": 0,
      "measured_seconds": 86012,
      "loss_percent": 0.1,
      "reason": "no_answer",
      "median_milliseconds": 10,
      "jitter_milliseconds": 0.9,
      "fastest_milliseconds": 8.7,
      "slowest_milliseconds": 214,
      "problem": ""
    }
  ],
  "window_end_unix_seconds": 1797780060,
  "window_start_unix_seconds": 1797693660
}
```

`data_file_path` is the file in which the recorder stores the [statistics](#the-statistics-of-pings) of the target.

In `ip_versions`, you can compare the averages of the targets that are always measured over IPv4 with those that are always measured over IPv6. `target_count` is the number of these targets, of which `targets_with_data` have measurements in the time window. Without measurements, the averages are `null`. The list omits IP versions without such targets.

## `deriba hops`

`hops` contains the routers along the path to the target at the end of the time window:

```json
{
  "destination_hop_number": 3,
  "hops": [
    {
      "hop_number": 1,
      "addresses": ["192.168.1.1"],
      "names": ["fritz.box"],
      "domain": "fritz.box",
      "data_file_path": "/Users/me/.local/share/deriba/history/routers/Internet.Cloudflare/01.history",
      "sent": 16008,
      "lost": 0,
      "not_sent": 0,
      "measured_seconds": 80040,
      "loss_percent": 0,
      "reason": null,
      "median_milliseconds": 2.1,
      "jitter_milliseconds": 0.4,
      "fastest_milliseconds": 1.6,
      "slowest_milliseconds": 48,
      "continuing_median_milliseconds": 2.1,
      "continuing_loss_percent": 0,
      "problem": ""
    }
  ],
  "loss_starts_at_hop_number": 3,
  "route_entries": [
    {
      "observed_at_unix_seconds": 1797700020,
      "kind": "route_changed",
      "descriptions": ["the router at hop 2 changed from 192.0.2.1 to 192.0.2.9"],
      "destination_hop_number": 3,
      "hops": [
        {"hop_number": 1, "addresses": ["192.168.1.1"]},
        {"hop_number": 2, "addresses": ["192.0.2.9"]}
      ]
    }
  ],
  "route_since_unix_seconds": 1797700020,
  "target": {
    "target_identifier": "Internet.Cloudflare",
    "probe_name": "Traceroute",
    "host": "1.1.1.1",
    "ip_version": 4,
    "data_file_path": "/Users/me/.local/share/deriba/history/targets/Internet.Cloudflare.history",
    "measured_since_unix_seconds": null,
    "sent": 80010,
    "lost": 80,
    "not_sent": 0,
    "measured_seconds": 80010,
    "loss_percent": 0.1,
    "reason": "no_answer",
    "median_milliseconds": 10,
    "jitter_milliseconds": 0.9,
    "fastest_milliseconds": 8.7,
    "slowest_milliseconds": 214,
    "problem": ""
  },
  "window_end_unix_seconds": 1797780060,
  "window_start_unix_seconds": 1797693660
}
```

| Field | Meaning |
|---|---|
| `names`, `domain` | the DNS names of the `addresses`, and the domain of the first name, or `null` without a name |
| `data_file_path` | the file with the [statistics](#the-statistics-of-pings), which does not exist if the router has never responded |
| `continuing_median_milliseconds`, `continuing_loss_percent` | the lowest median and the lowest packet loss among this router, the later routers and the target, or `null` without measurements |
| `target` | the statistics of the target with the fields of [`deriba report`](#deriba-report) |
| `route_since_unix_seconds` | the time at which the route last changed or the computer connected to another network, or `null` if neither happened within the time window. The statistics begin at this time, or at the next full hour if it is more than 30 days ago. |
| `loss_starts_at_hop_number` | the hop number of the first responding router whose `continuing_loss_percent` is at least half of the packet loss of the target, or of the target itself without such a router. The value is `null` if the target lost less than 0.05% of its pings, or if the statistics of a router that has responded before are missing. |

Many routers respond to pings slowly or only partly, although they forward all other packets normally. Therefore, long round-trip times or packet loss at a router indicate a problem only if the corresponding `continuing` value is also high.

`route_entries` contains the changes to the route during the time window. `observed_at_unix_seconds` is the time at which the recorder detected the change, while `hops` and `destination_hop_number` describe the new route:

| `kind` | Meaning |
|---|---|
| `first_record` | The recorder determined the route for the first time. |
| `route_changed` | Other routers forward the packets, or the target has another hop number. |
| `addresses_added` | A router or the target responded for the first time, or a router responded from an additional IP address. |
| `length_changed` | Only the number of routers that do not respond has changed. |

## `deriba export`

`deriba export` prints this document with `--format json` instead of `--json`:

```json
{
  "end_unix_seconds": 1797780000,
  "hop_addresses": [],
  "hop_number": null,
  "host": "1.1.1.1",
  "marks": [],
  "measured_since_unix_seconds": null,
  "resolution_seconds": 300,
  "rows": [
    {
      "end_unix_seconds": 1797779700,
      "end_time_iso8601": "2026-12-20T18:15:00+03:00",
      "address": "1.1.1.1",
      "sent": 300,
      "lost": 3,
      "not_sent": 0,
      "measured_seconds": 300,
      "loss_percent": 1,
      "reason": "no_answer",
      "median_milliseconds": 14.1,
      "jitter_milliseconds": 0.8,
      "fastest_milliseconds": 12.9,
      "slowest_milliseconds": 31.2,
      "distribution_milliseconds": [
        12.9, 13.1, 13.3, 13.4, 13.6, 13.7, 13.8, 13.9, 14, 14.1,
        14.1, 14.2, 14.4, 14.5, 14.8, 15.2, 15.9, 17.3, 21.8, 31.2
      ]
    }
  ],
  "start_unix_seconds": 1797480000,
  "target_identifier": "Internet.Cloudflare"
}
```

| Field | Meaning |
|---|---|
| `rows` | at most 1,000 rows with the [statistics](#the-statistics-of-pings) of the pings. Rows without measurements contain 0 and `null`. |
| `resolution_seconds` | the length of the rows, which is 60 in time windows of up to 1,000 minutes, unless only the statistics per hour are still stored |
| `end_unix_seconds`, `end_time_iso8601` | the end of the row, also as text with the time zone of the computer |
| `hop_number`, `hop_addresses` | the hop number and the IP addresses of the router that you select with `--hop N`, otherwise `null` and an empty list |

`--format csv` writes the rows as a table without the other fields. The columns `distribution_1_milliseconds` to `distribution_20_milliseconds` contain the distribution.

## `deriba ping`

```json
{
  "notes": [],
  "probe_type": "Traceroute",
  "targets": [
    {
      "host": "one.one.one.one",
      "address": "1.1.1.1",
      "sent": 5,
      "lost": 1,
      "not_sent": 0,
      "measured_seconds": 5,
      "loss_percent": 20,
      "reason": "no_answer",
      "message": null,
      "median_milliseconds": 13,
      "average_milliseconds": 13.25,
      "fastest_milliseconds": 12,
      "slowest_milliseconds": 15,
      "jitter_milliseconds": 1.5,
      "round_trip_times_milliseconds": [12, 13, null, 15, 13],
      "route_measured": true,
      "destination_hop_number": 3,
      "hops": [
        {
          "hop_number": 1,
          "addresses": ["192.168.1.1"],
          "sent": 5,
          "lost": 0,
          "not_sent": 0,
          "measured_seconds": 5,
          "loss_percent": 0,
          "reason": null,
          "message": null,
          "median_milliseconds": 2,
          "average_milliseconds": 2.2,
          "fastest_milliseconds": 2,
          "slowest_milliseconds": 3,
          "jitter_milliseconds": 0.25,
          "round_trip_times_milliseconds": [2, 2, 2, 2, 3]
        }
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `message` | the latest error message of the lost pings, or `null` |
| `average_milliseconds` | the mean round-trip time, or `null` without a response |
| `round_trip_times_milliseconds` | the round-trip times in the order of the pings, with `null` for the lost ones |
| `route_measured` | `true` if Deriba also sent pings to the routers along the path to the host, which requires the probe `Traceroute` or `Traceroute6` |
| `hops` | the results of the routers along the path to the host |

The other fields are [the statistics of the pings](#the-statistics-of-pings).

## `deriba live`

Deriba prints one JSON object per line until all pings that you select with `--count` have ended, or until you stop the command with Ctrl-C or the signal SIGINT. The examples contain additional line breaks for readability. The first line, which has the kind `start`, describes the measurement:

```json
{
  "kind": "start",
  "started_unix_seconds": 1797780060.204,
  "notes": [],
  "targets": [
    {
      "target_identifier": "1.1.1.1",
      "host": "1.1.1.1",
      "probe_type": "ICMP",
      "interval_seconds": 1,
      "resolution_seconds": 1,
      "route_resolution_seconds": 5
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `started_unix_seconds` | the start of the measurement or, with `--target`, of the period that you select with `--last` |
| `resolution_seconds` | the length of the rows of the target, which is at least one second |
| `route_resolution_seconds` | the length of the rows of the routers, or `null` if Deriba does not measure them |

Deriba then prints a line of the kind `update` every second:

```json
{
  "kind": "update",
  "unix_seconds": 1797780064.705,
  "targets": [
    {
      "target_identifier": "1.1.1.1",
      "address": "1.1.1.1",
      "message": null,
      "rows": [
        {
          "end_unix_seconds": 1797780064.21,
          "end_time_iso8601": "2026-12-20T18:21:04+03:00",
          "address": "1.1.1.1",
          "sent": 1,
          "lost": 0,
          "not_sent": 0,
          "measured_seconds": 1,
          "loss_percent": 0,
          "reason": null,
          "median_milliseconds": 14,
          "jitter_milliseconds": null,
          "fastest_milliseconds": 14,
          "slowest_milliseconds": 14,
          "distribution_milliseconds": [14]
        }
      ],
      "summary": {
        "sent": 5, "lost": 1, "not_sent": 0, "waiting": 0, "loss_percent": 20,
        "last_milliseconds": 14, "median_milliseconds": 13, "fastest_milliseconds": 11,
        "slowest_milliseconds": 14, "jitter_milliseconds": 2
      },
      "hops": [
        {
          "hop_number": 1,
          "address": "192.168.1.1",
          "rows": [],
          "summary": {
            "sent": 1, "lost": 0, "not_sent": 0, "waiting": 0, "loss_percent": 0,
            "last_milliseconds": 3, "median_milliseconds": 3, "fastest_milliseconds": 3,
            "slowest_milliseconds": 3, "jitter_milliseconds": null
          }
        }
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `address` | the IP address of the target or the router, or `null` until Deriba knows it |
| `message` | why the latest ping failed, or `null` if the target responded or exceeded the time limit |
| `rows` | new [statistics](#the-statistics-of-pings) since the previous line. Sort the rows by `end_unix_seconds`, because Deriba prints rows with lost pings later than the others. |
| `summary` | the statistics of all pings since the start of the measurement, whose median and jitter refer to the latest 3,600 responses |
| `waiting` | the number of pings to which the target can still respond |
| `loss_percent` | in `summary`, the percentage of lost and unsent pings among those with a known result |
| `last_milliseconds` | the round-trip time of the latest ping, or `null` if the target did not respond to it |

The summary does not include pings that were interrupted because the computer fell asleep or connected to another network. Deriba reports these interruptions as separate lines:

```json
{
  "kind": "event",
  "unix_seconds": 1797783600.118,
  "start_unix_seconds": 1797780120.402,
  "event_kind": "computer_woke",
  "message": "The computer was asleep for about 58 minutes, unless its clock was set forward."
}
```

| `event_kind` | Meaning |
|---|---|
| `computer_woke` | The computer was asleep from `start_unix_seconds` to `unix_seconds`. |
| `retro_continued` | The command was suspended from `start_unix_seconds` to `unix_seconds`, although the computer was awake. |
| `clock_set_back` | The clock was set back. |
| `network_changed` | The computer connected to another network, or lost or regained its connection. |

For the last two kinds, `start_unix_seconds` and `unix_seconds` are equal. The last line has the kind `end` and the same fields as `update`. With `--target`, all lines describe the pings of the recorder, and the first `update` contains the rows of the period that you select with `--last`.

## `deriba config check`

```json
{
  "alert_count": 2,
  "configuration_path": "/Users/me/.config/deriba/config",
  "data_directory": "/Users/me/.local/share/deriba",
  "errors": [],
  "is_valid": true,
  "measured_target_count": 5,
  "probe_count": 3,
  "warnings": [
    {
      "position": {"file": "/Users/me/.config/deriba/config", "line": 24},
      "message": "unknown setting \"intervall\" in the section Targets Internet.Cloudflare (did you mean \"interval\"?). Deriba ignores this line"
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `is_valid` | `false` if the file contains errors. The recorder cannot load such a file, and the exit status is 1. |
| `warnings` | settings that Deriba ignores or cannot verify, for example the path of an alert program that does not exist |
| `position` | the file and the line of the problem, or `null` if the problem does not belong to a line |
| `measured_target_count`, `probe_count`, `alert_count`, `data_directory` | the numbers of the measured targets, of their probes and of the alerts, and the directory with the measurements, or `null` if the file contains errors |

## `deriba config explain`

```json
{
  "targets": [
    {
      "target_identifier": "Internet.Cloudflare",
      "is_measured": true,
      "position": {"file": "/Users/me/.config/deriba/config", "line": 22},
      "settings": [
        {"name": "host", "value": "1.1.1.1", "unit": "",
         "origin": {"kind": "set_here", "section": null,
                    "position": {"file": "/Users/me/.config/deriba/config", "line": 23},
                    "description": "set in the target section"}}
      ],
      "member_target_identifiers": [],
      "probe": {
        "probe_name": "ICMP",
        "probe_type": "ICMP",
        "position": {"file": "/Users/me/.config/deriba/config", "line": 16},
        "settings": [
          {"name": "interval", "value": "2", "unit": "seconds",
           "origin": {"kind": "set_here", "section": null,
                      "position": {"file": "/Users/me/.config/deriba/config", "line": 17},
                      "description": "set in the probe section"}},
          {"name": "timeout", "value": "1.5", "unit": "seconds",
           "origin": {"kind": "default", "section": null, "position": null,
                      "description": "default of ICMP probes"}}
        ]
      },
      "storage": {
        "data_file_path": "/Users/me/.local/share/deriba/history/targets/Internet.Cloudflare.history",
        "hop_directory": null,
        "kept_data": [
          {"resolution_seconds": null, "kept_seconds": 604800, "description": "individual pings for 7 days"},
          {"resolution_seconds": 60, "kept_seconds": 7776000, "description": "statistics per minute for 90 days"},
          {"resolution_seconds": 3600, "kept_seconds": 157680000, "description": "statistics per hour for 5 years"}
        ]
      },
      "alerts": [
        {"alert_name": "packetloss", "alert_type": "loss", "pattern": ">0%",
         "pattern_explanation": "The pattern matches if the packet loss is higher than 0% in the latest minute."}
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `is_measured` | `false` for groups and for targets that consist of other targets, which you can find in `member_target_identifiers`. `probe` and `storage` are `null` in these cases. |
| `position` | the file and the line of the section, or `null` for a probe without a section |
| `value` | the value of the setting, which is always a text |
| `unit` | `seconds`, `bytes` or another unit of a probe setting, or an empty text |
| `hop_directory` | the directory with the statistics of the routers, or `null` if the probe does not measure them |
| `kept_data` | how long the recorder stores the measurements. `resolution_seconds` is `null` for the individual pings. |
| `alerts` | the alerts of the target with the fields of [`deriba alerts`](#deriba-alerts) |

`origin` is the place at which the value was set. Its `position` is `null` for the kinds `target` and `default`:

| `kind` | Origin of the value |
|---|---|
| `set_here` | the section of the target or of the probe itself |
| `inherited` | the higher section whose name is in `section` |
| `target` | a setting of the target that replaces the setting of the probe with the same name |
| `default` | the default value of Deriba |

## `deriba config paths`

```json
{
  "paths": [
    {
      "kind": "configuration_file",
      "path": "/Users/me/.config/deriba/config",
      "exists": true,
      "chosen_because": "the XDG default, ~/.config"
    },
    {
      "kind": "daemon_socket",
      "path": "/Users/me/.local/state/deriba/deribad.sock",
      "exists": false,
      "chosen_because": "inside the state directory"
    }
  ],
  "problem": ""
}
```

| `kind` | File, directory or program |
|---|---|
| `configuration_file` | the file with the targets, the probes and the alerts |
| `data_directory` | the stored measurements |
| `state_directory` | the socket, the logs and the saved state of the recorder |
| `daemon_socket` | the socket of the [local API](api.md), which exists only while the recorder is running |
| `daemon_log`, `event_log` | the log of the recorder and the log of the [events](api.md#events) |
| `daemon_program` | the recorder |
| `notifier_app`, `wifi_program` | on Macs, the app that displays the notifications and the program that reads the Wi-Fi connection |

`chosen_because` is the reason for the location, such as an environment variable. `problem` is the reason why the recorder cannot start with these paths, or an empty text.

## `deriba alerts`

`deriba alerts list --json` prints the alerts of the configuration file:

```json
{
  "alerts": [
    {
      "alert_name": "packetloss",
      "alert_type": "loss",
      "pattern": ">0%",
      "pattern_explanation": "The pattern matches if the packet loss is higher than 0% in the latest minute.",
      "comment": "packet loss",
      "recipients": [
        {"recipient": "notification", "recipient_kind": "desktop_notification"},
        {"recipient": "oncall@example.org", "recipient_kind": "email"}
      ],
      "edge_triggered": true,
      "target_identifiers": ["Internet.Cloudflare", "Internet.Google"]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `alert_type` | `loss` if the recorder compares the pattern with the packet loss in percent, or `rtt` for the median round-trip time in milliseconds |
| `edge_triggered` | `true` if the recorder sends one message when the pattern begins to match and another one when it no longer matches, or `false` if it sends a message every minute while the pattern matches |
| `recipients` | the recipients of the alert, without those in the `alertee` settings of the targets. `recipient_kind` is `desktop_notification`, `email` or `program`. |
| `target_identifiers` | all measured targets that use the alert |

### A pattern

`deriba alerts explain --json` prints the meaning of a pattern in `pattern_explanation`. `alert_name` is `null` if you enter the pattern itself and not the name of an alert:

```json
{
  "alert_name": "packetloss",
  "alert_type": "loss",
  "pattern": ">0%",
  "pattern_explanation": "The pattern matches if the packet loss is higher than 0% in the latest minute."
}
```

`deriba alerts test --json` compares a pattern with the values that you enter for the previous minutes:

```json
{
  "alert_type": "loss",
  "complete_since_start": false,
  "history": [0, 5, null, 20],
  "pattern": ">10%",
  "pattern_explanation": "The pattern matches if the packet loss is higher than 10% in the latest minute.",
  "pattern_matches": true
}
```

`history` contains your values from the oldest to the latest minute, in percent or in milliseconds depending on `alert_type`, with `null` for unknown values. With the option `--complete-since-start`, the first value belongs to the first minute of the measurements, and `complete_since_start` is `true`.

### The test messages

`deriba alerts send-test --json` prints the results of the deliveries:

```json
{
  "deliveries": [
    {
      "alert_name": "packetloss",
      "target_identifier": "Internet.Cloudflare",
      "recipient": "notification",
      "recipient_kind": "desktop_notification",
      "succeeded": true,
      "error_message": null,
      "duration_milliseconds": 85
    }
  ]
}
```

If a delivery failed, `error_message` contains the reason, and the exit status is 1. `target_identifier` is the target that the test message names as an example.

## `deriba service`

With `--dry-run --json`, `deriba service install` and `deriba service uninstall` print the changes that they would make:

```json
{
  "commands_after": [
    ["launchctl", "bootstrap", "gui/501", "/Users/me/Library/LaunchAgents/org.deriba.plist"]
  ],
  "commands_before": [
    ["launchctl", "bootout", "gui/501/org.deriba"]
  ],
  "service_file_content": "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n",
  "service_file_exists": false,
  "service_file_path": "/Users/me/Library/LaunchAgents/org.deriba.plist",
  "service_manager": "launchd"
}
```

Deriba would run `commands_before` to stop the current service, write or delete the file at `service_file_path`, and then run `commands_after`. `service_file_exists` is `true` if the file already exists, and `service_file_content` is its new text, or `null` for `deriba service uninstall`. `service_manager` is `launchd` on macOS and `systemd` on Linux.

## `deriba doctor`

```json
{
  "problem_count": 1,
  "sections": [
    {
      "kind": "configuration",
      "title": "Configuration",
      "checks": [
        {"state": "problem", "description": "/Users/me/.config/deriba/config:5: unknown probe \"Nope\". Run `deriba probes` to see the available probes"}
      ],
      "notes": []
    },
    {
      "kind": "network",
      "title": "Network",
      "checks": [
        {"state": "ok", "description": "The computer is connected to the internet over IPv4 through en0. In the configuration file, the host _gateway stands for the router 192.168.1.1."},
        {"state": "absent", "description": "The computer is not connected to the internet over IPv6."}
      ],
      "notes": []
    }
  ]
}
```

The `kind` of a section is `platform`, `paths`, `configuration`, `network`, `icmp`, `alert_delivery` or, for the recorder, `daemon`.

| `state` | Meaning |
|---|---|
| `ok` | The check was successful. |
| `absent` | Something is missing or not running, which is not necessarily a problem, for example IPv6 or a file that does not exist yet. |
| `problem` | Deriba detected a problem, usually with instructions to solve it in `description`. `problem_count` is the number of these checks. If it is not 0, the exit status is 1. |

## Marks

In `marks`, the commands `deriba export`, `deriba diagnose` and `deriba outages` list the events of the time window that can explain a change in the measurements:

```json
{"description": "The computer was asleep.", "end_unix_seconds": 1797779157, "kind": "asleep", "start_unix_seconds": 1797778557}
```

| `kind` | Meaning |
|---|---|
| `asleep` | The computer was asleep. |
| `daemon_not_running` | The recorder was stopped. |
| `daemon_started` | The recorder started for the first time, or after its previous run had ended unexpectedly, for example because of a power failure. |
| `network_changed` | The computer connected to another network. |
| `vpn_connected`, `vpn_disconnected` | A VPN connected or disconnected. |
| `wifi_roamed`, `wifi_channel_changed` | The Wi-Fi connection changed to another access point of the same network, or to another channel. |
| `load_test` | Deriba measured the connection under full load. |
| `repair` | Deriba made or undid a repair. |
| `note` | The user added a note, for example with `deriba note`. |

`asleep`, `daemon_not_running`, `load_test` and `repair` are periods. For the other events, `start_unix_seconds` and `end_unix_seconds` are equal.
