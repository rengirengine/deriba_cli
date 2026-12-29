---
title: Dashboard
summary: Examine and repair the internet connections of your Macs remotely, and manage rules, notifications and roles.
section: Companies
order: 16
---

In the dashboard, the members of your company can see which Macs and offices have a connection problem. Depending on their [role](#roles), they can also start the available repairs remotely. If more than one Mac in an office requires the same repair, Deriba combines these Macs in one entry on the Overview page, from which you can repair all of them.

## Repairs and rules

Repairs that you start in the dashboard begin within about a minute if the Mac is online. If the Mac remains asleep or offline for 10 minutes, the server cancels the repair. On offline Macs, Deriba makes the automatic repairs that your rules allow, and reports them as soon as the Mac can reach the server again.

Deriba initially restarts Wi-Fi, requests a new IP address and clears the DNS cache automatically on the Macs of your company, and asks for permission before all other repairs. Under Settings, Repairs, administrators can require Deriba to ask for permission before all repairs, or restrict it to suggestions. On the Overview page, they can enter rules for all Macs, an office or a single Mac, for example "Never disconnect the VPN in Berlin". After the instruction "Pause Berlin until Monday", Deriba neither makes automatic repairs nor sends notifications for this office until Monday at 7:00.

With "Undo", you can restore the settings that a repair from the dashboard has changed. All other repairs can be undone only on the Mac itself.

## Notifications

Deriba notifies you when an office has been offline for 3 minutes, and when a repair has been waiting for your permission for 2 minutes. Deriba recognizes such an outage if at least three Macs in the office lose their connection at the same time. Another notification follows when the office is online again, or when somebody has approved or postponed the repair. Between 7:00 and 22:00, you are also notified when Deriba has not received any data for 10 minutes from a Mac that is marked as a server. At night, Deriba sends these notifications only if you have allowed them.

At 8:00 in the time zone of your company, Deriba sends a summary of the open problems, the office problems of the last 24 hours and the automatic repairs, unless there is nothing to report. The open problems include the servers that have been offline since the night.

All members receive the notifications by e-mail until you connect Slack, Microsoft Teams or your ticket system under Settings, Notifications. Owners receive messages about costs immediately and always by e-mail.

## Roles

On the Team page, administrators and owners can invite people and assign one of four roles to them:

| Permission | Viewer | Help desk | Administrator | Owner |
|---|---|---|---|---|
| View Macs, problems and measurements | yes | yes | yes | yes |
| Ask questions, and start or undo repairs | no | yes | yes | yes |
| Add and remove Macs, name offices, change rules and notifications | no | no | yes | yes |
| Invite people as viewers or for the help desk | no | no | yes | yes |
| Send tasks to [Claude Code and Codex](agents.md), and read the answers | no | no | yes | yes |
| Manage administrators, owners, the API key, the [seats](plans.md) and the company | no | no | no | yes |

Under Activity on the same page, all members can read the latest 50 entries of the log, for example who started a repair or changed a rule.

## Claude or ChatGPT

Claude and ChatGPT can answer questions about your Macs and explain problems that Deriba cannot repair. To use one of these services, an owner adds an API key under Settings, Claude or ChatGPT. You can create the key in the [Claude Console](https://platform.claude.com/settings/keys) of Anthropic or on the [API platform](https://platform.openai.com/settings/organization/api-keys) of OpenAI.

Anthropic or OpenAI charges your company directly for the answers. As soon as the costs reach the monthly limit, which is $20 until an owner changes it, Deriba stops using the service until the next month. Repairs and rules do not require an API key.
