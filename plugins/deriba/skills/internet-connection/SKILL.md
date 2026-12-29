---
name: internet-connection
description: Determines with Deriba why the internet connection, the Wi-Fi connection or a website is or was slow or interrupted on this computer. Use it for questions about the current connection, an earlier time or the internet provider, and for a report to the provider.
---

# The internet connection of this computer

Deriba measures the internet connection of this computer continuously. Use its tools before you run
commands such as `ping`, which describe only the current state of the connection.

| Situation of the user | Tool |
|---|---|
| reports a current problem or a slow connection | `get_card` |
| mentions a time, such as "at 3" | `look_at_time` |
| asks about the problems of the last days | `list_problems` |
| asks whether the router or the internet provider causes a problem | `list_hops`, for the time of the problem |
| cannot reach a website | `check_website` |
| wants to report outages to the internet provider | `write_report`, whose text you show unchanged |
| asks for a repair | `show_repair` |

You cannot repair the connection yourself. `show_repair` opens Deriba on this computer, where the user
gives the permission for the repair. Do not change the network settings with other commands, because
Deriba cannot undo these changes.

If the tools are not available, the user has to install Deriba. If Deriba does not have any
measurements, the user can start the recorder with `deriba start`.
