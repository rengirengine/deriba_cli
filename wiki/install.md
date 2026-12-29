---
title: Install, update and remove
summary: Requirements, installation, updates, the license and the complete removal of Deriba.
section: Start
order: 2
---

## Requirements

| Edition | Requirements |
|---|---|
| App for macOS | macOS 26 or later and Apple silicon |
| Command line on macOS | macOS 13 or later and Apple silicon, or [a build from source](#build-from-source) on Intel Macs |
| Command line on Linux | glibc 2.31 or later |

On Linux, Deriba measures the connection and names the causes of problems, but it does not make repairs. macOS is also required for the load test `deriba load --measure`, tasks for Claude Code and Codex, the recorder for all users and the language model of Apple Intelligence.

## The app for macOS

Download the disk image from the website of Deriba, open it, and move Deriba to the Applications folder. If you also want to use `deriba` in the terminal, install [the command line](#the-command-line), which shares the recorder and the measurements with the app. To install Deriba on the Macs of your company, use [the package](company.md) instead.

## The command line

Download the archive for your system from the [releases on GitHub](https://github.com/rengirengine/deriba_cli/releases). Your GitHub account requires access to this private repository.

| System | End of the file name |
|---|---|
| macOS on Apple silicon | `darwin-arm64.tar.gz` |
| Linux on x86-64 | `linux-amd64.tar.gz` |
| Linux on arm64 | `linux-arm64.tar.gz` |

Extract the archive into `~/.local`, for example version 1.0.0 for macOS:

```sh
mkdir -p ~/.local
tar -xzf deriba-1.0.0-darwin-arm64.tar.gz -C ~/.local --strip-components 1
```

If the shell cannot find `deriba` afterwards, add the directory of the program to `PATH` in `~/.zshrc` or `~/.bashrc`:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

### Completion of commands

To complete commands and targets with the Tab key, change the configuration of your shell:

| Shell | Change |
|---|---|
| zsh | Add `eval "$(deriba completion zsh)"` to `~/.zshrc`. |
| bash | Add `eval "$(deriba completion bash)"` to `~/.bashrc`. |
| fish | Run `deriba completion fish > ~/.config/fish/completions/deriba.fish`. |

### Permissions on Linux

Deriba sends pings through ICMP sockets, which not all Linux distributions allow for users without root permissions. If `deriba doctor` reports a problem with these sockets, an administrator can allow them for all users:

```sh
echo 'net.ipv4.ping_group_range = 0 2147483647' | sudo tee /etc/sysctl.d/90-ping.conf
sudo sysctl -p /etc/sysctl.d/90-ping.conf
```

To measure [the routers along the path to a target](configuration.md#routers-on-the-way), Deriba also requires raw sockets. Repeat this command after each update, because Linux grants the permission only to the installed file:

```sh
sudo setcap cap_net_raw+ep "$(command -v deriba)"
```

### Build from source

Intel Macs and Linux systems with an older version of glibc require a build from source. Install Go 1.25 or later and the .NET SDK 10. On macOS, also install the command line tools of Xcode, and on Linux, `clang` and the development files of zlib (`zlib1g-dev` on Debian). Then run this command in the directory of the source code:

```sh
make install PREFIX="$HOME/.local" VERSION=1.0.0
```

## License

On Linux, all features are free, whereas the free trial on a Mac ends 14 days after the first start. Afterwards, these features require the full version, which costs $19.99 once:

- automatic repairs
- questions in your own words, also with Apple Intelligence
- automatic explanations of problems by Claude or ChatGPT
- the report for your internet provider
- measurements older than 24 hours in the app

The recording, the live measurements and the repairs that you start yourself remain free. When the trial ends, Deriba does not delete your measurements, which you can still export without a license.

You can buy the full version on the website of Deriba. After the payment, you receive the license key by e-mail. Enter the key in the settings of the app, under General, or in the terminal:

```sh
deriba license add KEY
```

Deriba verifies the key on your Mac without an account or an internet connection. If the recorder runs for all users of the Mac, an administrator has to add the license with `sudo`. All users can then read the key and the e-mail address in it. Macs that are connected to a company do not require a license.

## Update

Install the new version in the same way as the previous version. Your configuration and your measurements remain unchanged.

Before you extract a new archive, delete the previous programs, because files that the new version does not contain would otherwise remain on your computer:

```sh
rm -r ~/.local/lib/deriba
```

The app restarts its recorder itself after the update. If you use the command line without the app, restart the recorder in the terminal:

```sh
deriba stop
deriba start
```

## Remove Deriba

### Remove the app

1. If Deriba has installed its helper for repairs, run `sudo /Library/PrivilegedHelperTools/org.deriba.helper helper uninstall` in Terminal.
2. Open the settings of the app, select General, and turn off "Start recording at login".
3. Select Advanced, and then "Show in Finder" next to "Measurements".
4. Select "Stop Recording" in the menu Recording, and quit Deriba.
5. Move the app and the folder with the measurements to the Trash.

### Remove the package of a company

```sh
sudo /opt/deriba/uninstall.sh
```

This script undoes the temporary repairs, and deletes Deriba with all measurements on this Mac. If a configuration profile connects the Mac to your company, an administrator also has to remove the profile.

### Remove the command line

```sh
deriba service uninstall
deriba stop
sudo deriba helper uninstall
rm -r ~/.local/bin/deriba ~/.local/lib/deriba
```

To delete your measurements and settings as well, remove the directories `~/.local/share/deriba`, `~/.local/state/deriba` and `~/.config/deriba`.
