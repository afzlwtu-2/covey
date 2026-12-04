# Remote desktop (covey-rd/1)

Covey can show and control a paired device's screen: Linux (Wayland) desktops and Android phones, viewed from the Android or Linux app.

## Transport and security

- A viewer upgrades `POST /v1/desktop` on the paired mTLS (TLS 1.3) agent connection (header `Upgrade: covey-desktop`), using whatever route the device already uses: LAN, WireGuard or Tailscale. Nothing listens separately and no relay is involved.
- Access: `storage.DesktopAccess` returns `none`, `view` or `control`. With the ACL on, the rules decide (`desktop:view`, `desktop:control`, umbrella `desktop`; accepting control includes view). With the ACL off, only the owner's per-device grant counts (`covey-core desktop-access PEER LEVEL`, or Devices → device → Remote desktop access). It is never allowed just because the ACL is off.
- The host rechecks access every second and ends the session if the level drops. Only one session runs at a time. A host without a working input path reports view-only.

## Protocol

Frames are a 1-byte type and a 4-byte big-endian length, then the payload. Hello, Config, Feedback and Bye are JSON; Video and Input are binary (`internal/remotedesk/protocol.go`, `input.go`).

1. Viewer → Hello `{version: "covey-rd/1", codecs: ["h264"]}`, then Config `{width, height, fps, max_kbps, input_mode}`.
2. Host → Hello (screen size, backend, control, inputs), then the effective Config (encoder and starting kbps).
3. Host → Video: flags (bit 0 keyframe), a 64-bit PTS in µs, then an Annex-B access unit. The stream starts with a keyframe that includes SPS/PPS.
4. Viewer → Input. Pointer and touch positions are normalized to 0..65535. Keys are Linux evdev codes. The rest are text, wheel (1/120 detents; positive dy scrolls up and positive dx right, as in evdev), relative motion and global actions.
5. Viewer → Feedback about twice a second (bytes received, decode latency). It may also ask for a Keyframe, and Ping/Pong measures RTT.
6. Viewer → Pause (type 13, one byte: 1 paused, 0 resumed) when its screen leaves the front and comes back. A paused host sends no video, sound or pointer updates, holds the encoder at the minimum bitrate and resumes at a keyframe; clipboard, ping and bye still flow. Hosts that predate it ignore it, and `desktop attach` then drops the stream itself.

Latency and data:
- Encoders run low-latency: no B-frames, VBR with the viewer's cap as the ceiling, and keyframes only on request.
- Capture produces frames only on screen damage (PipeWire; MediaProjection repeats the last frame after 1 s).
- The host keeps at most 3 frames queued. If the network falls behind, it drops queued delta frames, forces a keyframe and cuts the bitrate by 30% (AIMD: +15% after 2 s stable).
- Measured on a moving 720p60 test pattern: CBR 4.8 Mbps against VBR 211 kbps (laptop, VA-API). On Waydroid, the phone viewer showed 259 kbps at 60 fps.

## Hosts (versioned backend registry)

| Backend | Capture | Input | Consent |
| --- | --- | --- | --- |
| `linux-kms-v1` (priority 110) | A root helper (`covey-core desktop-kms-helper`, started with `sudo -n` or directly when the agent is root) reads the scanout framebuffer through DRM (GETFB2 needs CAP_SYS_ADMIN) and passes dma-buf descriptors over a private `unixpacket` socket (peer UID 0 checked, path removed once connected). The agent imports them with GStreamer GL (surfaceless EGL; Mesa reads compressed modifiers such as Intel Gen12 RC CCS-CC that VA cannot), scales and converts to NV12 on the GPU, then encodes with VA-API. Frames only when the compositor flips a new framebuffer, plus a 1 s keepalive; one frame in flight (credit-based) | uinput absolute pointer and keyboard in the helper, created on first input and removed at session end. Touch drives the pointer | None. Needs passwordless sudo or a root agent; `COVEY_DESKTOP_NO_ROOT=1` turns it off. The hardware cursor plane is not captured, so `Hello.local_cursor` asks viewers to draw the pointer |
| `wayland-portal-v1` | xdg-desktop-portal ScreenCast → PipeWire → GStreamer (`vapostproc` + `vah264lpenc`/`vah264enc`, else x264/OpenH264), loaded at runtime with purego | RemoteDesktop portal (pointer, keys, touch; ASCII text through US key codes) | Desktop dialog once; restore token kept in `<state>/remote-desktop/portal-restore-token` |
| `android-app-v1` | MediaProjection → MediaCodec in the app; the agent connects over the abstract socket `@covey-desktop-host` (peer UID must match) | Root/Shizuku: `app_process` InputServer (InputManager injection). Standard: the Covey remote control accessibility service | Standard: system dialog each session. Root/Shizuku: PROJECT_MEDIA pre-allowed |
| `test-pattern-v1` | GStreamer `videotestsrc`, on request only (`COVEY_DESKTOP_BACKEND` or a request header) | none | none |

Requested resolution on phone hosts means the short side ("720p" is 720 px wide on a portrait phone), so the stream keeps the same detail in both orientations. When the phone turns, the host restarts the encoder at the new orientation and resizes the virtual display. The first new frame is a keyframe carrying the new size, and viewers resize from it. Input always maps to real screen pixels.

## Sound

Viewers ask for sound in Config (`audio`, `audio_kbps`, clamped to 16–128 and 32 by default in the app). The host confirms it in Hello and Config, then sends `MsgAudio`: an 8-byte PTS and one Opus packet (48 kHz stereo, 20 ms). Packets are sent as they come and never queued behind video. View-only viewers get sound too, since it is part of what they watch.

- Linux hosts (portal and root capture): `pulsesrc` on the default output's monitor (PipeWire's Pulse server) → `opusenc` with constrained VBR and DTX. Silence produces no packets. `COVEY_AUDIO_DEVICE` picks another source.
- Android hosts (Android 10+): AudioPlaybackCapture through the screen-sharing grant (media, game and unknown usages; apps that opt out and calls are never heard) → platform Opus encoder. Silent 20 ms frames are not encoded. It needs RECORD_AUDIO: Root and Shizuku grant it when sharing is turned on, and Standard asks in Settings → Share sound. If capture is unavailable, the session continues without sound.
- Viewers: `covey-core desktop attach --audio play` decodes and plays on Linux (`opusdec` with packet-loss concealment → `pulsesink`, 60 ms buffer). `--audio relay` passes packets to the Android app, which decodes them with MediaCodec into a low-latency AudioTrack and drops audio when more than 150 ms is waiting, so sound never drifts behind the picture.

## Cursor

Hosts whose video has no pointer (`Hello.local_cursor`) can send `MsgCursor` (JSON): visibility, the image's top-left corner in screen pixels, the screen size, and a PNG only when the shape changes (`serial` names it). Like a hardware cursor, it costs a few bytes per move, needs no video bits, and stays sharp at any stream resolution. Viewers draw the image scaled to the picture, and fall back to a plain arrow at their own pointer until a shape arrives. View-only viewers receive it too.

- `linux-kms-v1`: the helper reads the cursor plane (atomic `CRTC_X`/`CRTC_Y`, so the hotspot is already applied) each tick, and reads the 64×64 linear ARGB image when the cursor framebuffer changes (sent only if the pixels differ).
- `test-pattern-v1`: a synthetic arrow follows the viewer's pointer, for testing viewers without showing a real screen.

## Clipboard

Text clipboard sync (`MsgClip`, UTF-8, at most 1 MiB) runs both ways, but only in sessions with control, because clipboards often hold passwords. `Hello.clipboard` tells the viewer it is on. Each side remembers the last text exchanged, so nothing echoes back.

- Linux hosts (portal and root capture): `wl-paste --watch` and `wl-copy` through the ext/wlr data-control protocol (COSMIC, wlroots, KDE), so no window focus is needed. The watcher ends with the agent (parent-death signal). Needs `wl-clipboard`.
- Android hosts: text from the viewer is set on the phone. Phone copies are sent while Covey can see them; Android 10 and later let only the focused app or the keyboard read the clipboard.
- Viewers: the Linux app follows the local clipboard every second. Android has a Send clipboard button, because Android shows a notice on every background clipboard read. Text from the host is copied locally.

## Viewers

- `covey-core desktop attach PEER` runs the viewer side of the protocol. Android (`DesktopViewer.kt`) gets framed video on stdout and decodes it with MediaCodec into a Flutter texture. Linux uses `--render shm:PATH`: the CLI decodes with VA-API through GStreamer into a double-buffered RGBA file, and the runner's pixel-buffer texture maps it. Dart only relays status and input lines.
- `covey-core desktop view PEER` is a GStreamer test viewer; `desktop backends` lists the local capture backends.

## Evidence (2026-11-30)

- Go: protocol, session, drop/keyframe, AIMD, malformed-input and version tests. The mTLS end-to-end, attach and shared-memory render tests pass with `-race` against the real VA-API encoder.
- Waydroid phone viewer → laptop test host over the LAN: 60 fps.
- Linux app (headless Xvfb) → loopback host: 60 fps, 263 kbps, 3 ms RTT. Closing it removes the process and shared memory.
- Waydroid phone host (Standard) → laptop CLI: consent dialog, OMX.google.h264.encoder 1280×720, and a decoded frame showing the phone screen. A remote tap through the accessibility service pressed a button.

## Evidence (2026-12-01, Waydroid 720×1280, a probe running the `android-app-v1` backend under the app UID)

- Rotation: a 640×1136 portrait session switched to a 1136×640 landscape keyframe after rotating, and back to 640×1136 when turned again mid-session. Decoded keyframes were upright and full-frame. The first frame captured during the turn can still show the old layout sideways; the next frames are correct.
- Input mapping fix: injectors used the encoded size instead of the screen size, so taps on any scaled stream landed in the wrong place (the "first tap did nothing" of the earlier run). After the fix, the first tap of a scaled landscape session opened the Wiki, and a tap after turning to portrait hit the back arrow.
- InputServer: as the shell user (the Shizuku identity), touch taps worked; as root (`su`), Back keys and typed text in a native field worked. Typed text into a Flutter field fails on Waydroid for stock `input text` too, because Flutter never takes IME focus there.

## Evidence (2026-12-01, this laptop: Intel Alder Lake, COSMIC, 1920×1080 AB30 with modifier 0x0100000000000008)

- Root capture: session open in 304 ms and the first keyframe at 487 ms, 1280×720 from `vah264lpenc`. About 13 fps while the terminal was updating, and about 80 kbps after the first keyframe. CPU use was about 1% for the helper and negligible for the agent. A decoded keyframe was checked by statistics only (luma spread 22.7), not viewed.
- End to end over mTLS on loopback, `covey-core desktop view --frames 60`: the agent chose `linux-kms-v1` by itself; 60 frames, 404 KB including the keyframe. Helper, socket directory and input devices were gone afterwards.
- Direct VA import of the compressed 10-bit scanout is refused (not negotiated), which is why GL imports it. `ffmpeg -f kmsgrab` rejects the AB30 format.
- Input: `covey-core desktop-kms-helper --probe-input` created and registered both uinput devices and wrote a zero-effect event. Absolute pointer mapping on multi-monitor layouts is unverified.
- Wheel direction fix: covey-rd/1 wheel values follow evdev (positive dy scrolls up), and the portal path now negates them for Wayland axes. It was inverted before.

## Evidence (2026-12-01, clipboard and live root input)

- Clipboard against headless sway (`TestWaylandClipboardLive`, gated by `COVEY_TEST_WAYLAND=1`): set from the viewer with no echo back, and a host copy was reported.
- End to end over mTLS with the agent's clipboard on headless sway and `covey-core desktop attach`: `viewer → host ✓` reached the host clipboard, `host → viewer ✓` reached the viewer, and Hello reported `clipboard` and `local_cursor`.
- Waydroid phone host: viewer text appeared in Android's clipboard preview. A clipboard change made on the phone while the app was in front reached another session; the session that set it got no echo.
- Session tests: view-only sessions neither receive nor change the clipboard, and invalid UTF-8 is ignored.
- Live root input on this laptop's COSMIC desktop (`TestUinputPointerLive`, as root): a 100 px move through the uinput absolute pointer moved the cursor plane exactly 100 px, and the pointer was moved back. No clicks or keys were sent.

## Evidence (2026-12-01, cursor)

- Root capture on this laptop: the first update carried a 64×64 arrow (637-byte PNG) at the plane position. Moving the pointer 100 px through the session's own input produced updates at +100 px and back. The first input of a session now lands, because the helper creates its input devices at start whenever control is possible; before that, the compositor dropped the first events.
- Through the agent and `desktop attach`: Hello had `local_cursor`, and one cursor message with the PNG arrived.
- Linux app (headless Xvfb, test pattern): the host cursor was drawn at the centre, and after the viewer moved its pointer to 25%/25%, the drawn cursor followed the host's update (61–64 fps, 262–273 kbps, 1 ms RTT).
- Reconnecting right after closing no longer fails with `desktop_busy`; the host waits up to 2 s for the previous session to release. The CLI renderer now removes its shared-memory file on exit, so a killed app leaves nothing behind.

## Evidence (2026-12-01, sound)

- Linux host end to end over mTLS, with two temporary PipeWire null sinks (so the real speakers and audio were never touched): a 440 Hz tone captured by the agent was played by `desktop attach --audio play` into the second sink, and the recording measured 437 Hz at full level.
- Data: with sound, 50 packets/s. Opus payload was 64.4 kbps at the 64 target and 27.3 kbps at 32 on pink noise (constrained VBR; plain VBR overshot to about 82 kbps on a pure tone). In silence: 0 packets/s and 0 kbps.
- Session tests: sound is sent only when asked for (view-only included), and the bitrate is clamped.
- Waydroid phone host: Waydroid has no audio policy ("could not register audio policy"), so capture is unavailable there. The session reported sound off and kept streaming the picture. Physical-phone sound (capture and the Android viewer's playback) is unverified.

## Open gates

- Real Wayland portal capture on a COSMIC session: the first approval dialog, live input and restore-token reuse.
- Root capture: keyboard injection and clicks on the real desktop (only pointer motion was exercised), multiple monitors (the largest active plane is captured; the absolute pointer spans what the compositor maps it to), and screen mode changes (the session ends and asks to reconnect).
- Physical phones: hardware encoder low-latency keys, the full Root/Shizuku path from the app's own `su`/Shizuku launch, rotation on real hardware and battery use.
- Sound on a physical phone (capture and playback). Images in the clipboard, multiple monitors and HEVC/AV1 negotiation are not implemented.
