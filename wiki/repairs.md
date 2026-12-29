---
title: Repairs
summary: Which problems Deriba can repair on a Mac, and how you undo the repairs.
section: Repairs
order: 3
app: yes
---

<!-- not app store -->
Deriba asks for your permission before it repairs the internet connection of your Mac, unless you have allowed [automatic repairs](#automatic-repairs). It saves your current settings before the change, checks the connection for up to 60 seconds afterwards, and restores the settings if the problem persists.
<!-- end -->
<!-- app store -->
Deriba can repair two problems with your internet connection after you have given your permission. macOS does not allow apps from the App Store to change other network settings.

| Repair | Problem |
|---|---|
| Disconnect the VPN | The internet is reachable outside the VPN but not through the VPN. |
| Open the sign-in page | The network of a hotel or train requires you to sign in on a web page. |

After disconnecting the VPN, Deriba checks the connection for up to 60 seconds and connects the VPN again if the problem persists. For all other problems, Deriba describes what you can do yourself, such as restarting the router.
<!-- end -->
<!-- command line -->

| Command | Purpose |
|---|---|
| `deriba` | describes the current problem, and offers a repair if one is available |
| `deriba fix` | makes the suitable repair without asking for your permission |
| `deriba undo` | undoes the latest repair, or an older one if you add its ID from the column "record" of `deriba log` |
| `deriba log` | lists the repairs with their times, results and records |
<!-- end -->

<!-- not app store -->
## Available repairs

Deriba changes your network settings only through the repairs in this table, even if Claude, ChatGPT or the server of your company requests another change.

| Repair | Problem | Permission |
|---|---|---|
| Turn on Wi-Fi | Wi-Fi is turned off, and your Mac is not connected to another network. | administrators |
| Restart Wi-Fi | The router and the servers on the internet do not respond over Wi-Fi. | administrators |
| Request a new IP address | The router and the servers on the internet do not respond over a network cable, or the router did not assign an IP address to your Mac. | the helper |
| Change the DNS server | The DNS server, which finds the addresses of websites, is not responding, while the DNS server of Cloudflare or Quad9 responds. | administrators |
| Clear the DNS cache | macOS uses outdated addresses of websites from its DNS cache, although the DNS server responds. | the helper |
| Turn off the proxy | The proxy, a server that forwards the connections of your programs, is not responding. | administrators |
| Turn off IPv6 | Websites load slowly because servers respond over IPv4 but not over IPv6, the newer version of the internet protocol. | administrators |
| Disconnect the VPN | The internet is reachable outside the VPN but not through the VPN. | everyone |
| Open the sign-in page | The network of a hotel or train requires you to sign in on a web page. | everyone |

The [helper](#the-helper) is a small background program with administrator rights, which the app installs before the first repair that requires it. If you do not use an administrator account, the repairs for administrators require the helper as well.

Deriba does not change IP addresses that you entered manually, or settings that a VPN app or a configuration profile manages.
<!-- end -->

## Undo a repair

Select "Undo" on the page Overview of the app within 10 minutes after the repair. Later, enter "undo" in the text field on the same page<!-- command line -->, or run `deriba undo` in the terminal<!-- end -->.<!-- not app store --> Deriba cannot undo a restart of Wi-Fi, a request for a new IP address or the deletion of the DNS cache, because these repairs do not change any settings.<!-- end -->

<!-- not app store -->
## Temporary repairs

Changing the DNS server, turning off the proxy and turning off IPv6 are temporary repairs. Deriba restores your previous setting as soon as your DNS server or your proxy responds again, or when your Mac connects to another network. After turning off IPv6, it checks once an hour whether servers respond over IPv6 again. Deriba does not overwrite changes that you make yourself in the meantime.

If macOS refuses to restore the setting, Deriba repeats the attempt for about two minutes before it names the setting that you have to change yourself in System Settings.

## Automatic repairs

Deriba asks you once whether it may restart Wi-Fi, request a new IP address and clear the DNS cache automatically. If your Mac is connected to a company, Deriba does not ask you this question, because the company decides about these repairs. After the same temporary repair has solved the problem three times with your permission, Deriba asks whether it may make this repair automatically in the future. Deriba never disconnects the VPN, turns on Wi-Fi or opens the sign-in page automatically.

Automatic repairs require the recorder, the background program that measures your connection, and after the trial also [the full version](install.md#license). Deriba waits until the problem has lasted for a minute and makes at most three automatic repairs within 24 hours. It does not repeat a repair automatically for 24 hours after you have undone it.

Restarting Wi-Fi and requesting a new IP address interrupt all connections. Deriba postpones these two repairs while a program uses the microphone, your Mac still receives data, or an SSH or screen sharing connection is open.
<!-- end -->
<!-- command line -->

## The helper

If you use Deriba without the app, install the helper in the terminal, and repeat the command after each update of Deriba:

```sh
sudo deriba helper install
```

The helper has root permissions, but it accepts only the names of the available repairs. Before the helper makes a repair, it checks whether your user account may request the repair, whether your company permits it and whether the problem exists. `sudo deriba helper uninstall` undoes the temporary repairs and removes the helper.

## Names for scripts

To start a particular repair in a script, add its name to `deriba fix`. Deriba refuses repairs that do not match the current problem.

| Name | Repair | Permission |
|---|---|---|
| `open_sign_in_page` | Open the sign-in page | everyone |
| `turn_on_wifi` | Turn on Wi-Fi | administrators |
| `turn_off_proxy` | Turn off the proxy | administrators |
| `renew_address` | Request a new IP address | the helper |
| `restart_wifi` | Restart Wi-Fi | administrators |
| `disconnect_vpn` | Disconnect the VPN | everyone |
| `clear_name_cache` | Clear the DNS cache | the helper |
| `change_name_server` | Change the DNS server | administrators |
| `turn_off_ipv6` | Turn off IPv6 | administrators |
<!-- end -->
