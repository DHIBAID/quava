# quavad platform layout

```
quavad/
  main.go             flags, signals, profiling; builds the daemon
  platform_<os>.go    picks quavad/<os> for that OS's builds
  common/             the daemon: IPC, sessions, transfers, mounts, services
    platform.go       the Platform struct and one interface per OS feature
  linux/              the Linux Platform (systemd, D-Bus, MPRIS, audio, uinput, FUSE)
  windows/            the Windows Platform: a sample, clipboard sync only so far
  shared/             Platform pieces that work on more than one OS (clipboard)
  models/             the IPC JSON shared with the CLI
```

## Rules

- `common` makes no OS calls. Anything that differs per OS is a field of
  `common.Platform`, and the daemon reaches it only through that field.
- Every file in an OS package starts with `//go:build <os>`. Go does not apply
  build constraints to directory names, only to file names and tags.
- Only `platform_<os>.go` imports an OS package. Importing a package whose
  files are all excluded breaks the build on other OSes.
- Imports go one way: `<os>` → `common` and `shared`, and `main` → `common`
  and `<os>`. `common` never imports an OS package or `shared`.
- `common` decides what the daemon does; `shared` and `<os>` are how a feature
  is done on an OS. Code that works on several OSes goes in `shared`, not
  copied into each OS package.
- Platform fields marked optional may be nil, and the daemon runs without that
  feature. The required ones must be implemented; one an OS can't offer
  returns `common.ErrUnsupported`.
- Each OS package ends `platform.go` with `var _ common.X = impl{}` checks, so
  a changed interface fails the build in the right place.

## Building and checking

- `make build` builds quavad and quava for every OS in the Makefile's
  `GOOSES` into `build/<os>-<arch>/`. `make build-<os>` builds one.
- `make lint` checks each OS separately, because a file tagged for one OS is
  invisible to the others. Run it before pushing a change to `common`.

## Adding an OS

1. Create `quavad/<os>/` with `//go:build <os>` on every file, and a
   `New(store, hooks) common.Platform`.
2. Add `quavad/platform_<os>.go` that calls it.
3. Add the OS to `GOOSES` in `daemon/Makefile`, with a `build-<os>` target.
4. Run `make build-<os> lint`.

## Windows status

`GOOS=windows go build ./quavad ./cli` works. The Windows platform has:

- the control socket: AF_UNIX in `%AppData%\quava`, which the CLI dials
  unchanged (Windows 10 1803 or later)
- clipboard sync, through `shared.Clipboard`

Everything else reports `common.ErrUnsupported` (`windows/unsupported.go`) or
is left out. To add a feature, implement it in `windows/` and replace
`unsupported{}` for it in `windows.New`.

libquava still reaches D-Bus from `session` (MPRIS, closing notifications).
That builds on Windows but fails at runtime, and only gets logged.
