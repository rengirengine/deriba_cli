# The App Store app

The app from the Mac App Store runs the recorder inside the App Sandbox. The scripts in `contrib/macos/appstore` copy the programs into the bundle of the app and sign them.

## Bundle

```text
Deriba.app/Contents/
  MacOS/Deriba                             the app
  Helpers/DeribaAgent.app/Contents/
    MacOS/deriba-agent                     the login agent, which starts the recorder
    Helpers/deriba                         the worker and the commands
    Helpers/DeribaNotifier.app             the desktop notifications
    Helpers/deriba-wifi                    reads the Wi-Fi connection
    Helpers/deriba-model                   asks the model of Apple
    Resources/                             deribad
  Library/LaunchAgents/LABEL.plist         starts the login agent
```

The app registers the agent with `SMAppService.agent(plistName:)`.

| Programs | Entitlements | File |
|---|---|---|
| app | `app-sandbox`, `network.client`, `network.server`, `files.user-selected.read-write`, `application-groups` | `app.entitlements` |
| `deriba-agent` | `app-sandbox`, `network.client`, `network.server`, `application-groups` | `agent.entitlements` |
| all others | `app-sandbox`, `inherit` | `inherit.entitlements` |

ICMP probes require both network entitlements.

## Build

Leave `DERIBA_LICENSE_PUBLIC_KEY` and `DERIBA_WEBSITE` empty, because the App Store sells the full version:

```sh
make clean
make build
```

`embed.sh` runs as the last Run Script phase of the app target:

```sh
APP_GROUP=ABCDE12345.deriba ~/src/deriba/contrib/macos/appstore/embed.sh "$TARGET_BUILD_DIR/$WRAPPER_NAME"
```

- The phase requires `ENABLE_USER_SCRIPT_SANDBOXING = NO` and the input file `$(TARGET_BUILD_DIR)/$(INFOPLIST_PATH)`.
- Build for arm64 only (`ARCHS = arm64`) unless all embedded programs are universal. To create universal programs, build each of them for both architectures and merge them with `lipo -create`.
- `embed.sh` fails if a program lacks an architecture or requires a newer macOS than `MACOSX_DEPLOYMENT_TARGET`. In Debug builds, it prints a warning.

`embed-test.sh` tests the script, and `make sandbox-test` runs the recorder inside the sandbox with local targets.

## App group

The app and the agent share the files `config`, `data` and `state` in `~/Library/Group Containers/GROUP`. `DERIBA_APP_GROUP` contains the identifier of the group.

The path of the socket can contain at most 103 bytes, so the user name and the identifier of the group can have 51 characters together. Keep the identifier short.

## Interface of the app

The app runs the bundled `deriba` for everything and reads the [JSON documents](../json.md). It does not read the data files.

- It sets `DERIBA_APP_GROUP` for each command.
- It adds `--unlicensed` to `deriba ask` while the user has neither the trial nor the full version, because the bundled `deriba` does not know the purchases. The option locks questions and the report. Instructions such as "allow the VPN again" still work.
- It shows the sentence from standard error if a command fails. `deriba doctor`, `deriba config check` and `deriba alerts send-test` also return 1 with a complete document.
- It keeps one process of `deriba events --follow --json`, and reads the status again after each event and a few seconds after each minute.
- The recorder sends the notifications, because it also runs while the app is closed.

`deriba license`, `deriba connect`, `deriba start` and `deriba service` are available only in the app from the website.

## Limits of the App Sandbox

- **Repairs**: Only `open_sign_in_page` and `disconnect_vpn` are available, and never automatically. For all other problems, the card explains what the user can do.
- **Login service**: `deriba service` refuses to run.
- **Raw sockets**: `socket = raw` is not available. The probes use datagram sockets.
- **Alert programs**: They start only from system folders, `/Library`, `/Applications` and `~/Library/Application Scripts/GROUP`. `deriba doctor` cannot detect others, but `deriba alerts send-test` shows their errors. Programs that start their own session continue to run after the time limit.
- **Exports**: The app writes the output of `deriba export` to the file that the user selects.
- **Wi-Fi**: The name of the network and the access point are unknown without permission for Location Services.
- **Local network**: macOS asks the user for permission. `NSLocalNetworkUsageDescription` contains the reason.

## Untested parts

These parts have not been tested inside the sandbox:

- both repairs, notifications and alert e-mails
- the request for access to the local network
- the Wi-Fi program, the counters of the interface and the load test
- the validation by App Store Connect
- universal programs
