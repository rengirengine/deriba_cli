# Deriba

Deriba is a program for macOS and Linux that finds the cause of connection problems, for example a weak Wi-Fi signal or an outage of your internet provider. On a Mac, it can also repair the connection with your permission. If the repair does not help, Deriba restores your previous settings.

```console
$ deriba
Your Mac cannot reach websites because the DNS server is not responding.
Deriba can change the DNS server. Until your DNS server responds again, Cloudflare or Quad9 receives
the names of the websites that you open. Internal servers may be unreachable.

Change the DNS server? Enter y or n: y

Deriba is changing the DNS server. The repair can take up to a minute.

The DNS server was not responding.
Your Mac can reach websites again. Deriba will restore your previous DNS server as soon as it
responds.
Run `deriba undo` to undo the repair.
```

You can also ask questions about your connection. Deriba answers them with Claude or ChatGPT, which require your own API key, or with Apple Intelligence on a Mac:

```console
$ deriba ask "Why was my connection interrupted at 3?"
Your Wi-Fi signal was weak between 14:55 and 15:10. Your internet provider did not have a problem.
```

The recorder, a background program, measures the round-trip times and the packet loss by sending pings to your router and to servers on the internet every second. You can use the measurements to examine past connection problems or to report outages to your internet provider. Deriba can also read the configuration files of SmokePing, an older program that records round-trip times.

## Documentation

Begin with [Getting started](wiki/getting-started.md). You can read all other help pages in the [wiki](wiki), or in the terminal with `deriba help wiki`.

If you want to change Deriba, read [Contributing](wiki/developers/contributing.md) and [Design](wiki/developers/design.md). The commands are written in Go, the recorder in Go and C#.

```sh
make            # builds bin/deriba and the recorder
make quick      # runs the fast checks
make wiki       # updates the help pages in the command line, the website and the Mac app
```
