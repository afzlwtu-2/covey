# Multi-instance Waydroid testing for Covey

Test direct connections on two or three Waydroid instances instead of the physical phone. Pairing, direct LAN transport, per-device access, Agent SSH, file transfer, relay pairing and background behaviour can all be tested without the phone. Keep the phone for hardware-only evidence (vendor battery killers, real Wi-Fi, mobile data) and record it as a separate evidence level in `docs/IMPLEMENTATION_STATUS.md`.

## Set-up

- `waydroid_add_profile` (`claude-*`, disposable, headless) and `waydroid_claim` up to three profiles. They share one bridge (for example `192.168.233.0/24`, the laptop is `.1`), are x86_64 and reach each other and the laptop directly (verify with `ping` through `android_shell`).
- Build the matching native core with `COVEY_ANDROID_ARCH=amd64 bash scripts/build_android_core.sh` (outputs are git-ignored), `adb connect <profile adb_target>`, then `launch_app` once per instance (`device` = adb target, args `--debug --verbose`, connect each DTD). Never `adb install` or `flutter build apk`.

## Android-only setup inside Waydroid

- `pm grant com.termux android.permission.POST_NOTIFICATIONS` (and `NEARBY_WIFI_DEVICES`).
- Waydroid's `eth0` is an Ethernet link and the agent uses it at once, with no approval step (check with `ps -A -o ARGS | grep 'libcovey_core.so agent'`: it shows `--interface eth0`; verified 2026-12-09).
- Bouncing `eth0` inside an instance (`ip link set eth0 down/up`) kills its TCP adbd; restart the profile or chain `setprop ctl.restart adbd` in a detached root command. Never `adb kill-server`: it ends every `flutter run` and other sessions' ADB links.
- Agent SSH needs Networks → Services → **Set up Terminal for incoming SSH** on the receiving instance (downloads the Termux bootstrap). The initiator also bootstraps its own terminal the first time it opens one.

## Driving the UI and direct pairing

- Waydroid reports a Wayland keyboard, so Covey treats it as a hardware keyboard and does not open its own keyboard there (verified 2026-12-03); to see the Covey keyboard test it on the phone.
- `adb shell input text` does not reach Flutter text fields. Use `flutter_driver_command` `tap` (`ByText`) and `enter_text`, `adb shell input tap` for coordinates, and `android_screenshot`.
- Direct pairing: on B open Add Device → Show my invitation, capture the screen with `adb exec-out screencap -p`, decode the QR with `zbarimg --raw` and enter the `db1-…` code on A (Add Device → Scan or enter invitation); confirm the fingerprint on A. That is the only tap: the invitation itself approves the pairing, so B needs no Approve request / Approve pairing (only `invite --manual` invitations, used by install over SSH and the e2e scripts, still wait for `approve`).
- Tests must never reach the real desktop: `cmd/covey-core` tests run with the session bus pointed at nothing (`TestMain`).

## Relay pairing with the laptop

- Create the invitation on the laptop with `covey-core --state ~/.local/share/covey invite --relay-class limited` (the JSON carries the relay grant and expires in five minutes; keep it out of Git and delete scratch copies), paste it on the instance, confirm the fingerprint, then `covey-core … approve <full id> "" 2h` on the laptop.
- Wait until the instance shows its relay as connected before testing.
- To exercise only the relay, run `ssh -o ProxyCommand="covey-core --state … --transport relay --approve-remote agent-ssh-proxy <peer>" db.<peer>`; for direct, use `--transport lan --interface <bridge> --lan-cidr <bridge ip>/24 --endpoint <ip:port>` (port from `avahi-browse -rtp _covey._tcp`).

## SSH grants

- A newly paired device is refused with `403 ssh_approval_required` and its access card shows "Terminal and commands" off until the owner turns it on (a written per-device grant, or the legacy approval).
- Test both the refusal and the granted case, over direct LAN and over the relay. The card must never show a service on that the agent will refuse.

## Background behaviour (Doze and appops)

- Confirm the foreground service and notification with `dumpsys activity services com.termux` and `dumpsys notification --noredact`.
- Run `input keyevent KEYCODE_HOME`, `input keyevent 223`, `dumpsys battery unplug`, `cmd deviceidle enable deep; cmd deviceidle force-idle`, `am set-standby-bucket … restricted` and `cmd appops set … RUN_ANY_IN_BACKGROUND deny`, then retry SSH over both the relay and the direct LAN.
- Waydroid has no vendor power manager, so a pass here does not clear a vendor-specific freeze; say so.

## Outbound rules and process networking E2E

- Outbound rules: run `python3 scripts/waydroid_gateway_e2e.py ADB_TARGET_A ADB_TARGET_B` after both debug launches. It pairs isolated Go agents, checks direct LAN policy in both directions and removes its scratch state.
- Process networking: run `python3 scripts/process_gateway_e2e.py CORE --filter` on Linux and `python3 scripts/waydroid_process_gateway_e2e.py ADB_TARGET LXC_PATH CONTAINER RESPONDER_IP vpn --responder-adb RESPONDER_ADB --allow-asymmetric-routes` on disposable Waydroid. Enable Covey VPN in the first profile for the VPN check and turn it off before selecting the script’s `root` mode. The VPN option temporarily loosens the host kernel’s strict reverse-path filtering inside the verified test profile and restores it on exit. The fixture also restores the isolated app policy and removes its test firewall chains.

## Cleanup

- Undo Doze and appops overrides (`dumpsys battery reset`, `cmd deviceidle unforce`, `am set-standby-bucket … active`, `cmd appops reset …`).
- `stop_app` each debug launch, `waydroid_release` the profiles, and remove any test peer from the laptop (`covey-core … revoke`/`remove`, then `relay approve <peer> off` and `relay push`).
- Record what was and was not exercised in `docs/IMPLEMENTATION_STATUS.md` as Waydroid evidence.
