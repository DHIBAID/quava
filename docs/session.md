# App states, flow, and session management

This covers the states a device goes through over its lifetime, what drives
transitions between them, and how `quavad` manages live connections. For the
wire-level handshakes themselves, see `docs/protocol.md`; for user-facing
commands and screens, see `docs/usage.md`.

There is no formal state-machine type anywhere in the code — states below are
inferred from where a device ID does or doesn't appear across three places:
the discovery watcher's `seen` map, the persisted config file, and the
daemon's in-memory session map. A device's real state is the combination of
those three, not a single field.

## The states

1. **Unknown** — no record anywhere. Nothing to show.

2. **Discovered, unpaired** — present in `discovery.Watcher.seen` (from mDNS
   announcements) or returned by a one-shot `quava discover`. This is a pure
   network fact and carries no trust; nothing expires an entry on a timer —
   only a failed dial to a stale address (`Watcher.Forget`) or a daemon
   restart clears it.

3. **Paired, not connected** — has a record in `config.yaml`
   (`Devices[peerID]`, a persisted `PairResult`) but no entry in the daemon's
   in-memory `sessions` map. Typically the result of `quava disconnect`, or
   `autoconnect off` on a device that was never manually connected.

4. **Paired, session active but peer not reachable (retrying)** — has an
   entry in `Daemon.sessions[id]` (a `ManagedSession`) whose `Active` session
   is `nil`. The daemon is in its dial/backoff loop, waiting for discovery to
   find the peer. This is the state most paired devices sit in between
   connections — it's "trying," not "idle."

5. **Paired, connected** — `Daemon.sessions[id].Active` holds a live
   `*session.Session`: the pairing-derived credential has been re-verified
   (the session handshake in `docs/protocol.md`) and the encrypted channel is
   up. Heartbeats run every 20s to detect silent drops.

6. **Unpairing (transient)** — either side sends `MessageTypeUnpair` over an
   active session (best-effort, 3s timeout) before deleting its own config
   record and all per-device settings. Both sides converge back to state 1/2
   independently; there's no shared "unpairing in progress" state visible to
   either side.

## What drives transitions

- **Daemon startup** calls `startAutoConnect()`, which starts a managed
  session (state 3 → 4) for every paired device with `autoconnect` on
  (the default). It does **not** wait for a discovery result first — the
  session's own dial loop calls into the shared discovery watcher as part of
  connecting.
- **`quava connect <id>`** / **`quava autoconnect on <id>`** start a managed
  session if one isn't already running (no-op otherwise).
- **`quava disconnect <id>`** cancels the managed session's context outright
  and removes the map entry (state 4/5 → 3). This is the one transition that
  does **not** auto-retry — the entry is gone, not just idle, so reaching
  state 4 again requires `quava connect` or a daemon restart (if autoconnect
  is still on).
- **Discovery** is a single watcher shared by the whole daemon process, not
  one poller per session; each session's dial step asks the shared watcher
  to find its peer rather than running its own mDNS queries.
- **Pairing success/failure/cancel** moves a device between state 2 and 3 —
  see `docs/protocol.md` for the handshake itself.

## Reconnection and retry

Once a managed session exists (state 4 or 5), it runs an infinite loop for as
long as that session's context is alive: dial (6s TCP connect timeout) →
handshake → run (dispatch + heartbeat) until failure → back off → repeat.
Backoff starts at 1s, doubles on each consecutive failure, caps at 30s, and
resets to 1s on any successful connect. A heartbeat goes out every 20s and
must get a reply within 15s or the connection is considered dead; that, or
any read error, ends the current connection and drops straight back into the
retry loop — this is all automatic. The only manual steps are starting a
managed session in the first place (`quava connect`, or autoconnect at
daemon startup) and stopping one (`quava disconnect`).

## Daemon restart and session persistence

`quavad.service` is socket-activated by `quavad.socket`
(`ListenStream=%h/.config/quava/quavad.sock`), `Type=simple`,
`Restart=on-failure`. All session state — the `sessions` map, every
`ManagedSession`, every live `*session.Session` — lives only in process
memory. **A daemon restart drops every live connection**; there is no
handoff or resumption across the restart. On the new process, startup runs
`startAutoConnect()` again and re-establishes sessions for autoconnect-
enabled peers straight from `config.yaml`. In practice this is close to
transparent — devices reconnect within the dial/backoff window — but it's a
fresh handshake each time (fresh session keys per `docs/protocol.md`), not a
resumed one.

## What the CLI/IPC actually surfaces

A single IPC command, `devices`, backs both `quava status` and
`quava devices`, returning four things together in one `Response`:

- `Devices` — the persisted `PairResult` records from `config.yaml` (device
  ID, public key, name, protocol version, pairing timestamp, ...).
- `ConnectedDeviceIDs` — derived live, from which entries in
  `Daemon.sessions` currently have a non-nil `Active` session.
- `Settings` (`map[string]DeviceSettings`) — per-device toggles, mixing
  persisted config (`autoconnect`, `ssh_allowed`, `notification_sync`,
  `clipboard_sync`, `input_auto`) with one purely live field
  (`input_enabled`, reflecting whether this device currently holds the
  single global remote-input lock — only one connected peer can have remote
  input enabled at a time).
- `Status` (`map[string]DeviceStatus`) — the live battery/network/storage/
  bluetooth status last reported by each connected session. The IPC layer
  returns this on every `devices` call, but **no current CLI command
  displays it** — `quava status` only reads `Devices` and
  `ConnectedDeviceIDs`; `quava devices` only reads `Devices`. The Linux GUI's
  Devices page is what actually shows this data (see `docs/usage.md`).

What each command shows:

- **`quava status`** — a table of device ID, name, and `connected` /
  `disconnected`, where "connected" means the ID appears in
  `ConnectedDeviceIDs`. States 3 and 4 both show as `disconnected` — the CLI
  has no way to distinguish "idle, paired" from "actively retrying."
- **`quava devices [id]`** — dumps the raw persisted `PairResult` JSON only.
  No live state, no connected flag, no last-seen timestamp.

## Notes / open questions

- SSH tunnels are per-connection state inside a `Session` and are torn down
  with it; there's no field anywhere that surfaces a dropped tunnel to the
  CLI.
- "Last seen" / "last connected" isn't tracked anywhere as persisted state —
  only pairing time is.
