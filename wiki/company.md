---
title: Set up Deriba for a company
summary: Install Deriba on the Macs of your company, connect them to the dashboard and name your offices.
section: Companies
order: 15
---

## Install Deriba on the Macs

1. Create your company in the dashboard. After the trial, it requires one [seat](plans.md) per Mac.
2. Open Settings, Add Macs, and download the package and the configuration profile.
3. Upload both files to your device management, such as Jamf, Intune, Iru, Mosyle or Fleet, and assign them to five Macs. As soon as these Macs have appeared in the dashboard, assign the files to the other Macs.

The package requires macOS 13 or later and Apple silicon. Since the profile contains the link of your company, employees do not have to do anything to connect their Macs. They cannot change the settings of the profile.

If you do not use device management, copy the link to the instructions under Settings, Add Macs, and send it to your employees. You can also install the package yourself and connect the Mac in the terminal:

```sh
sudo installer -pkg Deriba.pkg -target /
sudo deriba connect https://deriba.example/join/YOUR-CODE
```

## Settings of the profile

| Key | Value |
|---|---|
| `CompanyLink` | the link with which the Mac connects to your company |
| `RepairLevel` | `alone` if Deriba may restart Wi-Fi, request a new IP address and clear the DNS cache automatically, `ask` if it has to ask before all repairs, or `advise` if it may only suggest solutions |
| `RepairsNever` | the [names](repairs.md#names-for-scripts) of the repairs that you prohibit |
| `AgentTasks` | `never`, `look` or `change`, the permission for [tasks for Claude Code and Codex](agents.md) |
| `AgentFolder` | the folder for these tasks |

Without `RepairLevel`, Deriba asks before all repairs. If the value of `RepairLevel` or `RepairsNever` is invalid, Deriba neither makes repairs nor accepts tasks. An unknown value of `AgentTasks` also prohibits all tasks.

With rules in the dashboard, you can restrict the permissions of the profile, but you cannot extend them. If you want to prohibit a repair regardless of these rules, add `RepairsNever` to the profile yourself, because the profile from the dashboard does not contain this key.

## Add an office

Deriba recognizes from the public IP address which Macs are at the same location. When at least three Macs share a location, Deriba asks on the Overview page of the dashboard whether it is an office. To confirm, enter the name of the office. Until then, Deriba treats the location as a home and transmits [less data](data.md#companies).

## Connection problems on the Macs

Deriba adds an icon to the menu bar, which employees can click to see the state of their internet connection and the name of your company, and to start the repair that Deriba suggests. Outages appear there after about 5 seconds, or after about 12 seconds on battery power.

Deriba waits for one to two minutes before it repairs a problem automatically, because many problems end without a repair.

## Components on a Mac

| Location | Content |
|---|---|
| `/opt/deriba` | the programs, which only root can change |
| `/usr/local/bin/deriba` | a link to the command `deriba` |
| `/Library/LaunchDaemons/org.deriba.recorder.plist` | the recorder, which measures the connection under the account `_deriba` without administrator rights |
| `/Library/PrivilegedHelperTools` | [the helper](repairs.md#the-helper), which makes repairs with administrator rights |
| `/Library/LaunchAgents/org.deriba.menu.plist` | the icon in the menu bar |
| `/Library/LaunchAgents/org.deriba.agents.plist` | the program for tasks, which ends immediately if tasks are not allowed |
| `/Library/Application Support/Deriba` | the configuration and the measurements |

## Remove a Mac

If you connected the Mac with a link, run `sudo deriba disconnect` on it. If a profile connected the Mac, remove this profile with your device management. The last rules of your company remain in effect on the Mac until the profile is removed.

Afterwards, open the page of the Mac in the dashboard and select "Remove this Mac", because the Mac occupies a seat until then. See [Install, update and remove](install.md#remove-the-package-of-a-company) if you also want to delete Deriba and its measurements.
