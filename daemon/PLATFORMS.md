# quavad platform layout

```
quavad/
  main.go             flags, signals, profiling; builds the daemon
  platform_linux.go   picks quavad/linux for Linux builds
  common/             the daemon: IPC, sessions, transfers, mounts, services
    platform.go       the Platform struct and one interface per OS feature
  linux/              the Linux Platform (systemd, D-Bus, MPRIS, audio, uinput, FUSE)
  models/             the IPC JSON shared with the CLI
```

## Rules

- `common` makes no OS calls. Anything that differs per OS is a field of
  `common.Platform`, and the daemon reaches it only through that field.
- Every file in an OS package starts with `//go:build <os>`. Go does not apply
  build constraints to directory names, only to file names and tags.
- Only `platform_<os>.go` imports an OS package. Importing a package whose
  files are all excluded breaks the build on other OSes.
- Imports go one way: `<os>` → `common`, and `main` → both. `common` never
  imports an OS package.
- Platform fields marked optional may be nil, and the daemon runs without that
  feature. The required ones must be implemented; one an OS can't offer
  returns `common.ErrUnsupported`.
- Each OS package ends `platform.go` with `var _ common.X = impl{}` checks, so
  a changed interface fails the build in the right place.

## Adding an OS

1. Create `quavad/<os>/` with `//go:build <os>` on every file, and a
   `New(store, hooks) common.Platform`.
2. Add `quavad/platform_<os>.go` that calls it.
3. Build with `GOOS=<os> go build ./quavad`.

## Not done yet

`common` still reaches Linux-only code through libquava: `session` pulls in
D-Bus (MPRIS), `file-transfer` pulls in go-fuse, and `models` uses
`unix.Renameat2`. Until those are split by OS too, `quavad` builds only for
Linux.
