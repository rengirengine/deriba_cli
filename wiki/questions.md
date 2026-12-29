---
title: Questions and instructions
summary: Ask questions about your connection, set rules for repairs, and connect Claude or ChatGPT.
section: Repairs
order: 4
app: yes
---

Enter a question, for example "Why was my connection interrupted at 3?", in the text field on the page Overview of the app<!-- command line -->, or after `deriba ask` in the terminal<!-- end -->. In the same place, you can enter instructions that change the behavior of Deriba, such as "never touch the VPN".
<!-- command line -->

```console
$ deriba ask "Why was my connection interrupted at 3?"
Your Wi-Fi signal was weak between 14:55 and 15:10. Your internet provider did not have a problem.
```
<!-- end -->

## Instructions without Claude or ChatGPT

Deriba follows these instructions even while your computer is offline:

| Instruction | Effect |
|---|---|
| undo | undoes the latest repair |<!-- not app store -->
| pause until Monday | stops the automatic repairs until Monday at 8:00 |
| pause for 2 hours | stops the automatic repairs for the next two hours |
| continue | ends the pause of the automatic repairs |<!-- end -->
| never touch the VPN | prevents Deriba from disconnecting the VPN and from offering this repair |
| allow the VPN again | permits Deriba to offer this repair again |
| what did I allow? | lists your rules for repairs |
| report | writes a report for your internet provider about the outages of the last 7 days |
<!-- not app store -->

You can prohibit other repairs in the same way, for example with "never change the DNS server".
<!-- end -->

## Connect Claude or ChatGPT

Claude, a service of Anthropic, or ChatGPT, a service of OpenAI, can answer all other questions. Deriba requires an API key, which you create in your account at one of these companies. The company charges this account for the answers, even if you have a subscription to Claude or ChatGPT.

| Service | Page for the API key | Cost of one answer |
|---|---|---|
| Claude | [Claude Console](https://platform.claude.com/settings/keys) of Anthropic | about 4 cents |
| ChatGPT | [API platform](https://platform.openai.com/settings/organization/api-keys) of OpenAI | about 2 cents |

To enter the key, select General in the settings of the app, and then "Connect" next to "Claude or ChatGPT". Deriba recognizes the service from the key, which replaces the previous one. As soon as the costs reach $5 in a month, Deriba does not send further questions until the next month unless you set a higher limit.
<!-- command line -->

```sh
deriba llm connect     # asks for the API key
deriba llm limit 10    # sets the monthly limit to 10 dollars
```
<!-- end -->

Without an API key, Deriba uses the free language model of Apple Intelligence, which requires macOS 26 or later and must be turned on in System Settings. Its answers are less detailed, but your question does not leave the Mac.

After the trial, questions in your own words and the report require [the full version](install.md#license), even if Apple Intelligence answers. You can still enter the other instructions.

## Data sent to Claude and ChatGPT

Depending on the connected service, Anthropic or OpenAI receives your question, the current state of your connection, your rules for repairs, up to ten problems of the last three days and the latest five repairs. The previous question and its answer are included if they are less than 10 minutes old. Claude and ChatGPT can also request the measurements of a period of up to 24 hours, and a check whether a particular website is reachable.
<!-- not app store -->

If your company has added an API key, Deriba asks through the server of the company first, and uses your own key only if this server does not return a usable answer.
<!-- end -->

Deriba replaces IP addresses, hardware addresses, and the names of your computer, VPNs, proxies and servers with placeholders such as `[VPN 1]`. The names of your targets, for example `Internet.Cloudflare`, remain readable.

Claude and ChatGPT cannot run commands on your computer. They can suggest one of the [available repairs](repairs.md#available-repairs) or a new rule, but Deriba asks for your permission before it makes the repair or accepts a rule that extends its permissions.

Deriba also asks Claude or ChatGPT automatically for an explanation when the recorder, the background program that measures your connection, detects a problem that Deriba cannot repair. It asks about the same problem at most once in 24 hours, or again after an hour if the answer was not usable.
<!-- command line -->

## Use Deriba in the apps of Claude and ChatGPT

You can ask questions about your measurements without an API key in the Claude app, the ChatGPT app for Mac, Claude Code and Codex. These apps start `deriba mcp`, which reads the measurements on your computer. Claude and ChatGPT can suggest a repair there, but only you can start it. Run `deriba help mcp` to see the settings for the apps.

Enter this command in Claude Code to install the plugin of Deriba:

```text
/plugin install deriba --marketplace rengirengine/deriba_cli
```

For Codex, run `codex plugin marketplace add rengirengine/deriba_cli` in the terminal, and install the plugin from `/plugins` in Codex. Your GitHub account requires access to the private repository that contains the plugins.
<!-- end -->
