---
title: Stored and transmitted data
summary: Which data Deriba stores on your computer, and which data Claude, ChatGPT and your company receive.
section: Reference
order: 19
---

Deriba measures your internet connection. It does not record your visited websites. We do not use your data for advertising or analytics. If you use Deriba only on your own Mac, we do not receive any data.

## On your computer

Deriba stores its measurements, events and repairs on your computer, and does not transmit them until you connect a company, Claude or ChatGPT. The recorder, the background program that measures your connection, deletes the results of individual pings after about 7 days, statistics per minute after at most 90 days and statistics per hour after 5 years.

The events, such as changes of the network, contain the IP addresses of your computer and your router, the names and access points of your Wi-Fi networks, and the text of your notes. Remove these details before you send the output of `deriba events` to somebody else.

Your API key for Claude or ChatGPT and your latest question with its answer are stored in files that only your user account can read.

## Contacted servers

To measure the connection, the recorder contacts your router and the servers and websites in your [configuration](configuration.md), by default those of Cloudflare, Google, Quad9 and Apple. On a Mac, it also contacts servers of these four companies about every 30 seconds to test the connection, even if you have selected other servers. The companies receive the public IP address of your network, to which they send the responses, but none of your measurements.

If your DNS server is inaccessible, Deriba can temporarily use the DNS server of Cloudflare or Quad9, which receives the names of the websites that your Mac opens. Deriba asks for your permission first if you or your company did not allow this behavior permanently.

## Claude and ChatGPT

Deriba can use Claude, a service of Anthropic, and ChatGPT, a service of OpenAI, with an API key. These services receive the question, the previous question with its answer, the checks and measurements of the connection, the latest problems and repairs, and permissions to Deriba. Deriba replaces IP addresses and the names of Macs, VPNs, people and offices with placeholders.

The names of websites that you mention in a question are not replaced. See [Questions and instructions](questions.md#data-sent-to-claude-and-chatgpt) for the periods of the other data and for the questions that Deriba asks automatically. Unless you or your company has added an API key, Deriba does not transmit any questions. If you [use Deriba in the apps of Claude or ChatGPT](questions.md#use-deriba-in-the-apps-of-claude-and-chatgpt), these apps receive your measurements without an API key.

## Companies

If you connect your Mac to a company, Deriba sends a report to the server of the company about once a minute, or every 10 to 30 seconds during a problem. On this server, which we operate, the people whom your company has invited can read the reports in the dashboard.

| Data | In an office | At home |
|---|---|---|
| Name and model of the Mac, whether it is portable or virtual, the versions of macOS and Deriba, and the name of the signed-in user | yes | yes |
| Time of the last report, from which your company can see whether the Mac is on | yes | yes |
| Current problem | yes | only if Deriba offers a repair |
| Past problems and repairs | with the time | only with the day, except for repairs that your company started |
| Packet loss and round-trip times per minute | yes | no |
| Questions to Claude or ChatGPT | your questions and automatic ones | only your questions |
| Visited websites, names of networks and IP addresses of routers | no | no |

Deriba recognizes a location by its public IP address and treats it as a home until an administrator declares it an office by entering its name in the dashboard. Although problems at home are reported within a few minutes, the server stores and displays only their day.

If a Mac is marked as a server, Deriba transmits the same data as in an office, regardless of the location. Desktop Macs receive this mark automatically if nobody is signed in to macOS when they connect to the company. Administrators can change it in the dashboard.

Your questions pass through the server if your company has added an API key in the dashboard. Deriba adds the state of your connection and the times of the latest problems and repairs, including those at home. Neither your questions nor the answers to them are stored on the server or visible to your company.

From the dashboard, your company can start only the [available repairs](repairs.md#available-repairs) on your Mac. [Tasks for Claude Code and Codex](agents.md), which can read files, require an additional permission from you or, in the configuration profile, from your company.

See the [privacy page](/privacy/) for the time after which the server deletes the reports.
