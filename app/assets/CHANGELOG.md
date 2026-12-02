# Covey changelog

Each release has a `## X.Y.Z` heading followed by `- ` items. The app shows
these notes after an update and when a newer release is offered.

## 0.0.8

- Networks → Relays: a paired device that has not been approved yet waits in its own card with one-tap Approve as limited / trusted. A device that is waiting now names the device that approves it.
- Several relay owners: in Networks → Relays → Owners, an owner can make another device an owner by its device ID, or remove one. Owners approve devices and see every device on the relays, but never pair with each other.
- Agent alerts come only from agents you started in the Agents tab, or opened there at least once, and only to devices that have set up agents. Mute any agent from its menu.
- The Agents tab sends no live logs while it is closed or the app is in the background, and a long conversation opens with its latest messages and loads older ones in pages.
- Devices: the list refreshes by itself while the tab is open, so a device that finishes pairing from elsewhere appears without a manual refresh.
- Every old product name is gone from commands, files, services and the app, and the wire names changed, so every device must run this version. Reinstall rather than update from 0.0.7.
