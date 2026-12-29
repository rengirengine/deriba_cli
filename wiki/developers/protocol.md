# Worker protocol

`deribad` starts `deriba worker` and communicates with it through standard input and output. The protocol does not have a version number, because both programs are always installed together.

## Messages

Each message is a 4-byte big-endian length followed by UTF-8 JSON. Requests can contain up to 64 MiB. Clients can send several requests at once and match the responses by their `request_id`.

```json
{"request_id": 7, "operation": "worker.describe", "arguments": {}}
```

```json
{"request_id": 7, "succeeded": true, "result": {"worker_version": "0.9.0", "operating_system": "darwin", "architecture": "arm64"}}
```

```json
{"request_id": 8, "succeeded": false, "error": {"kind": "configuration_not_loaded", "message": "the worker has not loaded a configuration. Send configuration.load first"}}
```

| `kind` of an error | Meaning |
|---|---|
| `malformed_request` | The message is not JSON or not a request. |
| `unknown_operation` | The operation does not exist. |
| `invalid_arguments` | Arguments are unknown, missing or refer to unknown names. |
| `configuration_not_loaded` | Send `configuration.load` first. |
| `configuration_invalid` | The configuration contains errors. |
| `data_directory_locked` | Another worker uses the data directory. |
| `data_directory_changed` | The new configuration has another data directory. |
| `data_directory_failed` | The files in the data directory cannot be read or written. |
| `worker_stopping` | The worker received a signal to stop. |
| `internal_error` | The worker contains a bug. |

The worker ends when its standard input is closed. It then responds to open requests and saves its results, for at most 10 seconds. After SIGTERM or SIGINT, it stops measuring but continues to respond, because systemd sends the signal to `deribad` and to the worker at the same time.

## Operations

### `worker.describe`

It returns the version and the platform, as shown above.

### `configuration.load`

The arguments are `configuration_path`, `default_data_directory` and the optional `files`, which contain the `files` of an earlier result. The worker then uses these contents instead of the disk, so only a reload changes the configuration.

The worker begins to measure, and unchanged targets continue without a gap. If the operation fails, the worker keeps its present configuration.

The result contains:

- `configuration_path`, `files` (the content of each file in base64) and `warnings`
- `targets` with the fields of the [record](../json.md#the-other-records) `targets`, and `probe_name`, `alert_names` and `additional_recipients`
- `alerts` with `alert_name`, `alert_type`, `pattern`, `pattern_explanation`, `history_minutes_needed`, `recipient_list`, `edge_triggered` and `comment`
- `mail` with `sender` and `sendmail_program`

```json
{"recipient_kind": "email", "email_address": "oncall@example.org", "program_path": ""}
```

### `sampling.next`

The argument `after` is the number of the last record that the client has, or `null` for the records of the present configuration. If the client does not have a record, it can send `since_unix_seconds` instead. The records then begin with the hourly file that was the latest one at this time, so the first ones can be older.

```json
{"records": [{"record_number": 1797919321498, "kind": "minute", "...": "..."}], "records_are_missing": false, "problem": null}
```

The worker responds with the next [records](../json.md#deriba-records), or with an empty list after 30 seconds. All of them are saved on the disk. `records_are_missing` is `true` if the log no longer contains all records after the number. `problem` describes an error while the worker cannot write its results.

### `sampling.stop`

The worker stops measuring and responds with `{}` after it has saved its results.

### `alerts.evaluate`

`evaluations` contains objects with `alert_name`, `minutes` and `complete_since_start`. Each minute has `start_unix_seconds`, `measured_seconds`, `sent`, `lost`, `not_sent`, `loss_percent` and `median_milliseconds`. `complete_since_start` is `true` if the list contains all minutes since the start.

The result contains `pattern_matches` and `pattern_could_match_with_earlier_minutes` for each evaluation, in the order of the request. [Design](design.md#alerts) explains the last field.

### `problem.place`

The result contains the `summary` of `deriba diagnose` for the last 5 minutes as `place`. The value is `null` if the connection works, if it was not measured, or if the location of the problem is unknown. If a VPN hides the router (cause `router_hidden_by_vpn`), `place` contains the summary although the location is unknown.
