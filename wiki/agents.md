---
title: Tasks for Claude Code and Codex
summary: Let Claude Code or Codex examine and change files on the Macs of your company.
section: Companies
order: 17
---

Claude Code of Anthropic and Codex of OpenAI are programs that can read and change files. If one of them is installed on a Mac of your company, administrators can send it tasks such as "Why does the shop not start?" from the page of this Mac in the dashboard, where they also read the answers. Deriba rejects all tasks until the configuration profile or the user of the Mac allows them.

## Allow tasks

If you use a [configuration profile](company.md#settings-of-the-profile), select the permission and the folder under Settings, Add Macs before you download the profile. After a change, download the profile again and upload it to your device management.

| `AgentTasks` | Permission |
|---|---|
| `never` (default) | Deriba rejects all tasks. |
| `look` | Claude Code and Codex can read the files in the folder and propose changes. Codex can also read all other files of the user account. |
| `change` | After an administrator has read and approved the exact change, Claude Code and Codex can also make it. |

The folder in `AgentFolder`, for example `~/Projects`, must belong to the user of the Mac. Deriba does not accept hidden folders, `~/Library` or the whole home folder. Without a folder, Claude Code can read only the measurements of Deriba, and tasks for Codex are not possible.

On Macs without a profile, the users decide in the terminal whether they allow tasks:

```sh
deriba agents allow --folder ~/Projects --changes    # allows tasks
deriba agents                                        # lists the tasks and answers of the last 24 hours
deriba agents forbid                                 # stops the current task and prohibits new ones
```

Users can prohibit tasks even if a profile allows them. When a task starts, macOS displays a notification on the Mac. If the Mac is later connected to another company, its user has to give the permission again.

## Account and costs

The tasks use the account with which Claude Code or Codex is signed in on the Mac. Because Anthropic does not allow other products to use personal plans (Free, Pro, Max and Ultra), Claude Code requires an API key or a Team or Enterprise plan. We recommend an API account of your company with a spending limit, to which you can sign in with these commands:

```sh
claude auth login --console
printenv OPENAI_API_KEY | codex login --with-api-key
```

Claude Code ends a task when its costs reach about $2. Deriba does not limit the costs of tasks for Codex.

## Limits

| Action | Claude Code | Codex |
|---|---|---|
| Read files | only in the folder, except files that usually contain secrets, such as `.env` and private keys | all files of the user account |
| Change files | only in the folder | only in the folder |
| Run commands | no | yes, but without access to the network |
| Access websites | no | no |

Deriba carries out one task at a time on a Mac, for at most 10 minutes, and at most 10 tasks per hour. If the Mac does not receive a task within 10 minutes, for example because it is asleep, the task expires. After a task, Deriba ends all programs that belong to it. Only programs that Codex has detached from the task may continue to run, with the restrictions in the table.

Claude Code and Codex ignore files with instructions such as `AGENTS.md`, settings and hooks in the folder. Before Deriba sends an answer to the server, it removes private keys and common API keys, for example those of GitHub and Amazon, but it does not detect passwords.

Proposed changes are stored on the Mac for 24 hours, during which administrators can approve them. With the approval, the server sends only a reference to the stored change.

## Risks

> People who control the server of your company can send tasks and read the answers, including the contents of the folder. With the permission `change`, they can change all files in the folder, including programs that run later, such as a `Makefile`. Deriba verifies on the Mac that the approved change is the one that the server displayed, but it cannot verify that an administrator has read it.

Files in the folder can also contain instructions that mislead Claude Code or Codex. Select a folder without secrets, and allow `change` only if a version control system stores the earlier versions of the files.

We tested the tasks with Claude Code 2.1 and a server that imitates Anthropic. For Codex, we used only a program that imitates Codex. Send a few tasks to Codex on one Mac before you allow tasks on other Macs.
