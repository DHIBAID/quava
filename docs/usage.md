# Usage

This covers how to pair devices and drive Quava day to day: the `quava` CLI,
the Linux desktop app, and the Android app. For install steps, see the top-level
`readme.md`. For the wire format behind all of this, see `docs/protocol.md`.

## Pairing

Pairing is how a phone and a computer first trust each other. It happens once
per device pair; after that, they auto-connect.

1. On the phone, open Quava and keep it in the foreground.
2. On the computer, find the phone:
   - CLI: `quava discover` (searches for 10s by default; `-t/--timeout` to change it)
   - Desktop app: open the **Devices** page and choose **Find devices**
3. Pair with it:
   - CLI: `quava pair <peer-device-id>` (device IDs come from `discover`)
   - Desktop app: pick the phone from the discovered list, which opens a
     "Pair with `<name>`?" dialog
4. Both sides now show the same numeric verification code. Check that they
   match, then confirm on both:
   - CLI prompts exactly `Pairing code for <name>: NNN NNN` then
     `Confirm pairing? [y/N]: ` — anything other than `y`/`yes` (including
     just pressing Enter) is treated as a reject.
   - Desktop app shows a toast ("Waiting for the phone to show a pairing
     code…"), then a dialog reading "Check that this code matches the one
     on `<name>`:" with the code, and **Cancel**/**Pair** buttons; on success
     it shows "Paired. You can connect now."
   - Phone shows a "Pairing request" screen with the same code
5. If either side rejects, or `quava pair`'s `-t/--timeout` (default 2 minutes)
   elapses, pairing fails and nothing is trusted.

Rejecting or timing out is not destructive — nothing is saved, and you can
just try again. Once paired, both devices store each other's public key and a
shared secret; see `docs/protocol.md` for what's actually exchanged and why
the verification code can't be faked silently.

To forget a device, run `quava unpair <peer-device-id>` or use **Unpair** on
either side — this notifies the other device so both sides forget it, unless
it's unreachable, in which case only the local side forgets.

## The `quava` CLI

`quava` talks to the `quavad` background daemon over a local Unix socket; the
daemon must be running (see the readme for systemd setup). Every subcommand
prints `quava: <message>` and exits 1 on failure. `quava completion
bash|zsh` (used by `install.sh`) comes from Cobra's default completion
subcommand, not code Quava adds itself.

### Devices and connection

| Command | Does |
| --- | --- |
| `quava discover [-t <duration>]` | Search the network for unpaired Quava devices |
| `quava pair <peer-device-id> [-t <duration>]` | Pair with a discovered device |
| `quava unpair <peer-device-id>` | Forget a paired device (and tell it to forget this computer) |
| `quava devices [peer-device-id]` | List paired devices as a JSON array, or show one device as a single JSON object |
| `quava status` | Table of paired devices and whether each is connected |
| `quava connect <peer-device-id>` | Connect to a paired device now |
| `quava disconnect <peer-device-id>` | Disconnect from a paired device |
| `quava autoconnect <on\|off> <peer-device-id>` | Auto-connect when the daemon starts or the device appears (default: on) |

### Everyday actions

| Command | Does |
| --- | --- |
| `quava ping <peer-device-id>` | Send a push notification to the phone |
| `quava ring <peer-device-id>` | Make the phone play its alarm sound (find a lost phone) |
| `quava clipboard <push\|start\|stop\|sync-on\|sync-off> <peer-device-id>` | Send the clipboard once, or control automatic sync |
| `quava notification <both\|toHost\|toClient\|none> <peer-device-id>` | Choose which way notifications sync (default: `toHost`) |
| `quava input <enable\|disable\|auto-on\|auto-off> <peer-device-id>` | Allow remote mouse/keyboard control from the phone, now or automatically |
| `quava ssh <enable\|disable> <peer-device-id>` | Allow the phone to open an SSH terminal tunnel (default: disabled) |

### Notification filters (which Android notifications the host shows)

> **Known issue:** the CLI command below is implemented
> (`daemon/cli/commands/notification_filters.go`) but never registered with
> the root command, so `quava notification filters ...` currently doesn't
> run at all — the daemon IPC side (`notif-filters-get`/`notif-filters-set`)
> works, but nothing in the CLI calls it yet. The commands are documented
> here as designed, for whoever fixes the registration.

```
quava notification filters show
quava notification filters mute-app <app>
quava notification filters unmute-app <app>
quava notification filters only-app <app>
quava notification filters unonly-app <app>
quava notification filters mute-category <category>
quava notification filters unmute-category <category>
quava notification filters silent <drop|preserve|normal>
quava notification filters clear
```

`silent` decides how the host treats silent notifications the phone sends;
the phone's own notification settings decide what it sends in the first
place.

### Media (MPRIS players on the host)

```
quava media list                       # all MPRIS players
quava media active                     # the currently-active one
quava media set-active <bus-name>
quava media auto                       # let Quava pick the active player again
quava media play-pause|play|pause|stop|next|previous [bus-name]
quava media seek <offset-ms> [bus-name]
quava media seek-to <position-ms> [bus-name]
quava media shuffle <on|off> [bus-name]
quava media loop <none|track|playlist> [bus-name]
quava media volume <0.0-1.0> [bus-name]
```

When `bus-name` is omitted, the active player is used.

### Audio (system volume via PipeWire/PulseAudio)

```
quava audio list                       # output devices, default/volume/muted
quava audio volume <0.0-1.0> [device]
quava audio mute [device]
quava audio unmute [device]
quava audio default <device>
```

When `device` is omitted, the system default output is used.

## Desktop app (GTK)

The desktop app is a thin, optional GUI over the same daemon the CLI talks
to — you don't need both, but the GUI is friendlier for day-to-day use.

- **Devices** — discover, pair, connect/disconnect, ping, ring, unpair. Each
  connected device shows live status pills: battery level, Wi-Fi (with a
  strength word — Excellent/Good/Fair/Weak/Very weak — rather than a raw
  number), Ethernet, airplane mode, and Bluetooth on/off. When the daemon
  can't be reached at all, the page shows "Can't reach the Quava daemon" /
  "Start it with: systemctl --user start quavad"; with no paired devices,
  "No paired devices yet" / "Open Quava on your phone, then use Find devices
  below."
- **Media** — browse and control MPRIS players, matching `quava media`.
- **Audio** — list outputs, set volume/mute/default, matching `quava audio`.
- **Settings** — per-device toggles, grouped as CONNECTION (autoconnect),
  SYNC (notification sync direction, clipboard sync, "send clipboard now"),
  REMOTE INPUT (enable, auto-on), and FIND MY PHONE (ping/ring), plus
  Unpair. SSH access and notification filters have no desktop UI yet —
  toggle them with the CLI (`quava ssh`; notification filters are currently
  CLI-only in design but not wired up, see above).

Notification actions (reply, dismiss) that arrive from the phone are shown as
desktop notifications; replying opens a small GTK prompt window
(`quava-reply-prompt`).

## Android app

- **Home** — pairing/connection status, and launchers for Media, Remote
  input, and Terminal once connected.
- **Pair with your computer** — shown when not yet paired: keep the app open,
  choose **Find devices** on the computer, pick the phone, and check the
  codes match.
- **Notification settings** — grant notification access (required to forward
  notifications to the host) and configure forwarding.
- **Media control** — mirrors the host's active media player.
- **Remote control** — turns the phone into a touchpad/keyboard for the host,
  when the host has remote input enabled for this device.
- **Terminal** — opens an SSH session into the host, when the host has SSH
  access enabled for this device.
- **Unpair** — available from the Home screen; forgets the pairing on both
  sides.

## Troubleshooting

- `quava` says `cannot reach quavad: <dial error>` (e.g.
  `...: connect: no such file or directory`) — the daemon isn't running or
  the socket path is wrong; see the readme's systemd section. The CLI gives
  up dialing after 2s.
- `quava` says `quavad did not respond within 15s (it may be stuck): see
  systemctl --user status quavad and journalctl --user -u quavad` — the
  daemon accepted the connection but never replied; check those two
  commands as the message says.
- Remote input does nothing — the daemon's systemd unit needs the graphical
  session's environment imported; see the readme.
