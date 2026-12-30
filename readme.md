<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/media/icon-dark.svg">
    <img src="docs/media/icon-light.svg" alt="Quava icon: a duck whose round head forms a Q" width="96">
  </picture>
</p>

# Quava

Connect an Android phone to a Linux computer: notifications, clipboard, media
controls, remote input (touchpad and keyboard), ping/ring, and system volume.

<p align="center">
  <img src="docs/media/banner.png" alt="The Quava desktop app and phone app, both showing the computer's media player" width="800">
</p>

| Part | What it is | Where |
| --- | --- | --- |
| `quavad` | Background daemon (Go). Talks to the phone, owns all state. | `daemon/quavad` |
| `quava` | Command-line tool for the daemon (Go). | `daemon/cli` |
| Quava (desktop) | [Wails](https://v3.wails.io) app (Go + TypeScript). Optional, talks to the daemon. | `linux/` |
| Quava (Android) | Phone app (Kotlin, Jetpack Compose). | `android/` |

## Screenshots

**Desktop:** devices, media and settings. These follow your GitHub theme.

<table>
  <tr>
    <td width="33%">
      <picture>
        <source media="(prefers-color-scheme: light)" srcset="docs/media/desktop-devices-light.png">
        <img src="docs/media/desktop-devices-dark.png" alt="Desktop app: a connected phone with its battery, network and storage">
      </picture>
    </td>
    <td width="33%">
      <picture>
        <source media="(prefers-color-scheme: light)" srcset="docs/media/desktop-media-light.png">
        <img src="docs/media/desktop-media-dark.png" alt="Desktop app: the media player over a blurred copy of the album cover">
      </picture>
    </td>
    <td width="33%">
      <picture>
        <source media="(prefers-color-scheme: light)" srcset="docs/media/desktop-settings-light.png">
        <img src="docs/media/desktop-settings-dark.png" alt="Desktop app: connection and notification settings">
      </picture>
    </td>
  </tr>
</table>

**Phone:** home, media, touchpad, terminal and settings.

<table>
  <tr>
    <td><img src="docs/media/android-home.png" alt="Phone app: the connected computer and its tools"></td>
    <td><img src="docs/media/android-media.png" alt="Phone app: controlling the computer's media player"></td>
    <td><img src="docs/media/android-touchpad.png" alt="Phone app: the touchpad with left, middle and right buttons"></td>
    <td><img src="docs/media/android-terminal.png" alt="Phone app: a terminal on the computer"></td>
    <td><img src="docs/media/android-settings.png" alt="Phone app: notification settings"></td>
  </tr>
</table>

## Releases

Tagged releases (`vX.Y.Z`, [SemVer](https://semver.org/)) are built automatically and
published to [GitHub Releases](https://github.com/DHIBAID/quava/releases): daemon/CLI
binaries (`amd64`/`arm64` tarballs), a `.deb`/`.rpm`/AppImage for the desktop app, and a
signed Android APK. See `.github/workflows/release.yml`.

## Install on Linux

### Quick install

Installs the daemon, CLI, and desktop app (GUI) from the latest GitHub release:

```sh
curl -fsSL https://raw.githubusercontent.com/DHIBAID/quava/main/install.sh | bash
```

This sets up the systemd user service, shell completions, and `uinput` access, and
installs the GUI as an AppImage (amd64 only; see `install.sh` for details). To build
from source instead, see below.

### What you need

Runtime (daemon):

| Needs | Why | Fedora package |
| --- | --- | --- |
| systemd user session, D-Bus session bus | runs the daemon, notifications, media players | `systemd`, `dbus` |
| `/dev/uinput` access | remote input (see `make uinput`) | kernel module `uinput` |
| PipeWire (`wpctl`) **or** PulseAudio (`pactl`) | system volume and output devices; picked automatically | `wireplumber` or `pulseaudio-utils` |
| An MPRIS media player | media page (Spotify, Firefox, VLC, mpv, ...) | |
| GTK4 | reply prompt for notification actions (`quava-reply-prompt`, built by `make systemd`) | `gtk4` |
| `rsvg-convert` or ImageMagick (optional) | shows SVG-only app icons next to media players | `librsvg2-tools` or `ImageMagick` |

Build:

| Needs | Why | Fedora package |
| --- | --- | --- |
| Go 1.27 or newer | `go.mod` requires it | `golang` |
| `make` | install and lint targets | `make` |
| GTK4 development files (optional) | builds `quava-reply-prompt`; skipped with a warning if missing | `gtk4-devel` |

### Daemon and CLI

```sh
cd daemon
make systemd        # builds quavad + quava, installs a socket-activated user service
```

`make systemd` also sets up `uinput` access (it asks for sudo, and you need to log
out and back in once). `make update-systemd` rebuilds and restarts after code
changes. `make clean-systemd` removes everything, including the config.

Look at the daemon's logs:

```sh
journalctl --user -u quavad.service -f -n 50
```

The daemon's HTTP pprof debugger is **disabled by default** because profiling
endpoints expose process memory to other local users. For a temporary debugging
session, run `QUAVA_ENABLE_PPROF=1 quavad` (or set
`Environment=QUAVA_ENABLE_PPROF=1` in a temporary systemd user-service override
and restart the service). This opt-in serves pprof on `127.0.0.1:6060`; unset
the variable and restart the daemon when finished.

The user systemd unit needs the graphical-session environment. If remote input says
no desktop session is available, run this from your desktop session and restart the
service:

```sh
systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY XDG_RUNTIME_DIR XDG_SESSION_TYPE
systemctl --user restart quavad.service
```

### Desktop app

| Needs | Fedora package | Debian/Ubuntu package |
| --- | --- | --- |
| Go 1.26 or newer | `golang` | `golang` |
| Node.js 20+ and npm (builds the frontend) | `nodejs npm` | `nodejs npm` |
| GTK 3 and WebKitGTK 4.1 development files | `gtk3-devel webkit2gtk4.1-devel` | `libgtk-3-dev libwebkit2gtk-4.1-dev` |
| GCC, make, pkg-config | `gcc make pkgconf-pkg-config` | `build-essential pkg-config` |

```sh
cd linux
make run        # build and launch
make install    # add Quava to your app menu (installs quava-gui and its icon)
```

The app follows the desktop's light/dark setting (through the XDG desktop portal)
and registers its own launcher entry and icon on every start, which is what makes
the icon show up in the dock on Wayland.

For development, `make dev` (needs the Wails CLI:
`go install -tags gtk3 github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`) rebuilds the Go
side on change and hot-reloads the frontend. After changing a Go service's methods,
run `make bindings` and commit the regenerated `frontend/bindings`.

## Install on Android

| Needs | Version |
| --- | --- |
| Android Studio or the Android SDK | compile/target SDK 37, min SDK 24 (Android 7.0) |
| JDK | 17 or newer (the Makefile assumes `/usr/lib/jvm/java-21-openjdk`; change `JDK` there) |
| Gradle | the wrapper `./gradlew` downloads the version in `android/gradle/wrapper/gradle-wrapper.properties` |
| ADB | for installing over USB or Wi-Fi |

Libraries (fetched by Gradle): Kotlin, Android Gradle Plugin, Jetpack Compose BOM with Material 3 and extended icons, Coil, AndroidX Media, Bouncy Castle, CBOR and JSch. See `android/gradle/libs.versions.toml` and `android/app/build.gradle.kts` for the current versions.

```sh
cd android
make run        # build, install and launch on a connected phone
```

Grant notification access when the app asks, so the phone can forward notifications.

## Development

```sh
cd daemon
make lint       # go vet, go fmt, golangci-lint, staticcheck, deadcode
```

`make lint` needs `golangci-lint`, `staticcheck` and `deadcode` on your `PATH`
(`go install honnef.co/go/tools/cmd/staticcheck@latest`,
`go install golang.org/x/tools/cmd/deadcode@latest`). For desktop changes, keep `gofmt` clean, `go vet` passing, and `make test` green, and keep the frontend and its generated bindings up to date.

Error-message style: `docs/error-style.md`. Everyday usage (CLI, desktop app,
Android app, pairing): `docs/usage.md`. Wire protocol, pairing/crypto scheme,
trust model: `docs/protocol.md`. App states, flow, and session management:
`docs/session.md`. Codebase layout across the four components:
`docs/architecture.md`. Feature status: `docs/feature-list.md`. Reporting a
vulnerability: `SECURITY.md`.

