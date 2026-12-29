---
title: Getting started
summary: Check your connection, repair a problem and start the recorder.
section: Start
order: 1
---

Deriba finds the cause of connection problems, for example a weak Wi-Fi signal or an outage of your internet provider. On a Mac, it can also repair the connection with your permission. If the repair does not help, Deriba restores your previous settings.

[Install Deriba](install.md) before you continue.

## Check the connection

Enter `deriba` in the terminal, or open the page Overview of the Mac app. If your connection has a problem, Deriba describes the problem and offers a repair, or recommends what you can do yourself:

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

You can also ask questions in your own words. Deriba answers them with [Claude or ChatGPT](questions.md#connect-claude-or-chatgpt) if you have added an API key, and otherwise with Apple Intelligence on a Mac:

```sh
deriba ask "Why was my connection interrupted at 3?"
```

## Record your connection

The recorder is a background program that measures your connection continuously. You can use the measurements to examine past connection problems or to report outages to your internet provider. Automatic repairs require the recorder as well.

In the Mac app, select "Start Recording" in the menu Recording. In the terminal, create a configuration before you start the recorder:

```sh
deriba config init
deriba start
```

The recorder then measures your router, the public DNS servers of Cloudflare, Google and Quad9, and the website of Apple. The first results of these targets are available within three minutes:

```sh
deriba status             # the latest minute of all targets
deriba show Cloudflare    # a chart of the last three hours
deriba diagnose           # the probable cause of a current problem
```

To start the recorder whenever you log in, run `deriba service install`. You can also start it before anybody logs in, or connect it to Prometheus. See [Run the recorder](recorder.md).

## Next steps

- Allow Deriba to [repair problems automatically](repairs.md#automatic-repairs).
- [Find the cause](diagnosis.md) of a slow or interrupted connection.
- [Send a report about outages](outages.md) to your internet provider.
- [Connect the Macs of your company](company.md) to the dashboard.
