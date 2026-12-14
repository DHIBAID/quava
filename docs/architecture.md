# Architecture

A map of how the code is organized across the four components, for anyone
making a change. For the wire protocol itself see `docs/protocol.md`; for
session/connection lifecycle see `docs/session.md`; for user-facing behavior
see `docs/usage.md`.

There's no root-level build tying the four components together — each has
its own Makefile (or Gradle wrapper) and builds independently; CI runs them
as separate jobs (see below).

## `daemon/libquava` (Go module `libquava`)

The shared library the daemon binary is built from. Layering, low-level to
high-level:

| Package | Owns |
| --- | --- |
| `models` | Shared data types (`DeviceStatus`, `ClipboardContent`, `Identity`, `PairResult`, `RemoteInput`, ...) imported by nearly everything else. |
| `crypto` | Ed25519/X25519 primitives, identity generation, device-ID derivation, transaction IDs. |
| `protocol` | CBOR message envelopes, frame sealing (ChaCha20-Poly1305), the `Conn` wrapper, the session-level handshake (hello/challenge/authenticate/ready). |
| `config` | The daemon's durable identity and paired-device store — YAML load/save, device records. Used by both `pairing` (to persist trust) and the daemon binary (to load at startup). |
| `discovery` | mDNS client + long-lived watcher. Pure network-presence layer, independent of pairing/crypto. |
| `pairing` | The pairing handshake (`Initiate`/responder). Sits on `protocol` + `crypto`, and calls into `config` to persist trust on success. |
| `session` | The `Session` type: dispatches feature messages (device status, clipboard, media, notifications, inputs, ping/ring, SSH) over an authenticated `protocol.Conn`. |
| `clipboard`, `media`, `notifications`, `inputs`, `ssh` | Feature implementations `session` wires in: clipboard watching, MPRIS/PipeWire control, the D-Bus notification bridge, `uinput` emulation, the SSH server/tunnel. Each is fairly self-contained. |
| `profiling` | Standalone optional pprof HTTP server; no dependency on the rest. |

## `daemon/quavad` (Go module `quavad`, the daemon binary)

The only thing that imports `session`, `discovery.Watcher`, and `config`
together — everything else only sees it through the Unix socket.

| File | Owns |
| --- | --- |
| `main.go` | Entrypoint: sets up config, starts the discovery watcher, calls `startAutoConnect`, opens the control-socket listener. |
| `daemon_lifecycle.go` | The `Daemon` struct's session lifecycle: `startSession`/`clearSession`/`startAutoConnect`, connect/disconnect/unpair/pair orchestration, the `sessions` map (see `docs/session.md`). |
| `daemon_ipc.go` | The Unix-socket JSON request handler — one `case` per command (`devices`, `pair`, `connect`, `media-*`, `audio-*`, ...), builds the `Response`. |
| `daemon_services.go` | Glue that pushes feature events out to every eligible connected session — e.g. `pushClipboardContent` fans a clipboard change out to every session whose peer has clipboard sync enabled. |
| `models/daemon.go` | `Daemon`, `ManagedSession`, `Request`/`Response`, `DeviceSettings` struct definitions. |

## `daemon/cli` (Go module `quava-cli`)

A thin client of `quavad`, structured one file per feature area:

- `main.go` + `commands/root.go` — Cobra root command wiring.
- `commands/*.go` — `devices.go`, `pair.go`, `peer.go` + `simple.go` (shared
  builders for `connect`/`disconnect`/`unpair`/`ping`/`ring`/`clipboard`/
  `notification`/`input`/`ssh`/`autoconnect`), `media.go`, `audio.go`,
  `notification_filters.go`, `status.go`.
- `models/cli.go` — the CLI's own copy of the request/response shapes. This
  is a **separate Go module** from `quavad`, so it does not import
  `quavad/models` directly; the two sides just agree on the same JSON shape.
- `utils/ipc.go` — `Dial`/`Call`/`PrintJSON`: dials the control socket at
  the path `libquava/config` resolves (so the CLI does reuse `libquava`,
  just not `quavad`'s own types), JSON-encodes the request, and times out
  after 15s waiting for a reply.

## `linux/` (GTK4 desktop app, C)

Organized one file per page, talking to `quavad` directly — no separate
model/viewmodel layer:

- `src/app/main.c` — entrypoint/`GApplication` setup.
- `src/ipc/ipc.c` — talks to `quavad` over the same Unix socket
  (`g_unix_socket_address_new`), an independent C/GLib reimplementation of
  the same socket protocol the Go CLI uses — not shared code.
- `src/commands/pair.c` — pairing-flow command logic.
- `src/ui/window.c` — main window shell.
- `src/ui/page_devices.c`, `page_media.c`, `page_audio.c`, `page_settings.c`
  — one file per page shown in `docs/usage.md`'s desktop-app section
  (Devices, Media, Audio, Settings).
- `src/ui/widgets.c`, `theme.c`, `icons.c` — shared widget helpers,
  light/dark theming, icon loading.
- `res/`, `packaging/` — the GResource bundle (stylesheet/icons) and
  `.deb`/`.rpm`/AppImage packaging — not app logic.

## `android/app/src/main` (Kotlin)

A flat package under `com.dhibaid.quava`, one file per responsibility
(mirroring the daemon's feature packages) plus a `ui/` subpackage for
Compose screens — not an MVVM-layered structure:

- `QuavaService.kt` — a foreground `Service`; the phone-side equivalent of
  `quavad`. Hosts the pairing server, the mDNS advertiser, and the other
  feature services below for as long as the app needs to stay reachable.
- `PairingServer.kt`, `PairingProtocol.kt` — the phone side of the pairing
  handshake.
- `SecureStreams.kt` — the phone side of the encrypted session transport.
- `MdnsAdvertiser.kt` — the phone side of discovery (advertises itself,
  mirroring `libquava/discovery` on the daemon side).
- `NotificationForwarder.kt`, `NotificationSettings.kt`,
  `HostNotificationManager.kt` — notification sync, both directions.
- `ClipboardService.kt`, `MediaControl.kt`, `HostMediaNotification.kt`,
  `RemoteInput.kt`, `RingController.kt`, `CallStateWatcher.kt`,
  `DeviceStatus.kt` — one file per feature, each mirroring a daemon-side
  feature package.
- `SshTerminal.kt`, `TerminalEmulator.kt` — the SSH client and terminal
  rendering behind the Terminal screen.
- `MainActivity.kt` — single activity hosting Compose navigation.
- `ui/HomeScreen.kt`, `MediaControlScreen.kt`, `NotificationSettingsScreen.kt`,
  `RemoteControlScreen.kt`, `SshTerminalScreen.kt`, `ui/theme/*` — the
  screens `docs/usage.md` documents, plus Compose theming.

## How it fits together

The Android app and `quavad` are two independent implementations of the same
wire protocol (`docs/protocol.md`): the phone's `PairingServer`/
`PairingProtocol` + `SecureStreams` against the daemon's `libquava/pairing` +
`protocol`, discovering each other via mDNS (`MdnsAdvertiser` on the phone,
`libquava/discovery` on the daemon) and pairing directly phone-to-daemon with
no third component involved. Once paired, `libquava/session` on the daemon
side and the matching Kotlin feature files on the phone exchange feature
messages over that one encrypted channel.

The Linux GTK app and the Go CLI are both pure local clients of `quavad` —
neither talks to the phone directly. They only read or command state through
the daemon's Unix-socket IPC, which is the same JSON-over-socket protocol
implemented twice (once in Go for the CLI, once in C/GLib for the GTK app)
rather than shared as a library.

## CI / build

No root Makefile; each component builds on its own, and CI runs them as
separate jobs:

- **`ci.yml`** — `daemon` (gofmt/vet/golangci-lint across all three Go
  modules, staticcheck, deadcode, build, on `ubuntu-latest`),
  `linux-desktop` (installs GTK4 dev packages on `ubuntu-24.04`, builds with
  strict warnings), `android` (assembles a debug APK).
- **`release.yml`** — `daemon-cli` (amd64/arm64 tarballs, matrix build),
  `linux-desktop` (`.deb`/`.rpm` via `nfpm`, AppImage via `linuxdeploy`),
  `android` (signed release APK from a decoded keystore), then `release`
  (publishes everything to GitHub Releases) — this is exactly what
  `install.sh` consumes.
