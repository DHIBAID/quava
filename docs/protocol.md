# Protocol and security

Quava has three layers: unauthenticated discovery on the LAN, an authenticated
pairing handshake that establishes long-term trust, and an encrypted session
protocol that every feature (clipboard, notifications, input, media, SSH, ...)
rides on after pairing.

## Discovery

`libquava/discovery/`

Devices find each other with a minimal, hand-rolled mDNS/DNS-SD implementation
over UDP4 multicast (`224.0.0.251:5353`), not a general DNS library.

There are two independent discovery paths that share the same packet format:

- A one-shot `discover` (used by `quava discover` / "Find devices") sends a
  PTR query for `_quava._udp.local.` and retries every 2s until it finds the
  specific peer it's looking for, or times out.
- The daemon's long-lived watcher, which backs every automatic reconnect,
  instead backs off per peer: it starts retrying 3s after a peer goes
  missing, doubles on each miss, and caps at 60s — with a 2s floor enforced
  between any two queries regardless of backoff state, so a burst of peers
  going missing at once can't flood the network.
- Responses carry PTR (service instance name), SRV (host + port), A (IPv4
  address), and TXT (`peer_device_id=<hex>`) records, assembled from
  potentially separate packets. A device is only considered "found" once both
  its peer device ID and address are known.

This layer has **no authentication** — anything on the same network segment
can see or spoof these records. All real trust is established during pairing.

## Pairing

`libquava/pairing/`, `libquava/crypto/pairing.go`

Pairing runs over a plaintext TCP connection and uses **numeric-comparison
authentication** (the same style as Bluetooth or KDE Connect's PIN pairing) —
not trust-on-first-use and not QR codes.

1. **PairRequest** (initiator → responder): initiator's device ID (the first
   16 bytes of SHA-256 of its Ed25519 public key), full Ed25519 public key, a
   32-byte random nonce, supported protocol versions, device name, requested
   capabilities.
2. **PairChallenge** (responder → initiator): responder's device ID/pubkey/
   nonce, the negotiated protocol version, the responder's ephemeral X25519
   public key, and a 6-digit verification code derived as
   `SHA-256("quava-pairing-code" || both static pubkeys || both nonces || transaction ID) mod 1,000,000`.
3. Both sides independently compute the same code and display it to the user
   on each device. Pairing only proceeds once a human confirms the codes
   match.
4. On confirmation, the two ephemeral X25519 keys are combined with ECDH, and
   `HKDF-SHA256` over that shared secret (salted with
   `SHA-256(nonce_initiator || nonce_responder)`, info `"quava-pairing-v1"`)
   produces a 32-byte `MasterSecret`.
5. **PairAuthenticate** (initiator → responder) and the responder's
   **PairConfirm**/**PairComplete** each carry an Ed25519 signature over a
   transcript digest binding a protocol name (`"quava-pairing"`, distinct
   from the session protocol's own name below — this keeps a pairing
   transcript from ever being replayed as a session transcript), a version,
   the transaction ID, both device IDs, both static public keys, both
   nonces, and both ephemeral public keys — plus `ConfirmationMAC`, an
   HMAC-SHA256 keyed by the master secret over `"quava-pair-complete"` and
   the transaction ID, so each side proves both identity (signature) and
   possession of the derived secret (MAC).
6. Both sides then derive the value that actually gets persisted:
   `PeerCredential = HKDF-SHA256(salt=SHA-256(txID), ikm=MasterSecret, info="quava-peer-credential-v1", 32 bytes)`.

What gets written to disk after a successful pairing: the peer's device ID,
its Ed25519 public key, device name, negotiated protocol version, granted
permissions, the 32-byte `PeerCredential`, and pairing metadata (timestamp,
verification code, transaction ID).

**Unpairing** is a single authenticated message (`MessageTypeUnpair`) sent
over an existing session. The receiving side deletes its trust record and all
per-device settings for that peer and acknowledges. There is no revocation
list or central authority — each side just drops trust locally, independently
of the other.

Primitives used: Ed25519 (identity/signatures), X25519 (per-pairing ephemeral
ECDH), SHA-256, HMAC-SHA256, HKDF-SHA256. There is no TLS and no certificate
authority — this is a bespoke, SIGMA-style authenticated-ECDH handshake.

## Secure session

`libquava/protocol/session.go`, `libquava/protocol/secure.go`

Every time two already-paired devices (re)connect, they run a short
handshake that proves both sides still hold the same `PeerCredential` — it
does **not** redo a key exchange:

1. **SessionHello** (plaintext): device ID, Ed25519 public key, a fresh
   32-byte nonce, protocol version.
2. **SessionChallenge**: the peer's own ID/pubkey/nonce plus
   `HMAC(PeerCredential, "challenge" || transcript)`, where the transcript
   binds the protocol name (`"quava-session"` — a different constant from
   pairing's `"quava-pairing"`, so a session handshake can't be replayed as
   a pairing one or vice versa), transaction ID, both device IDs, both
   public keys, and both nonces.
3. **SessionAuthenticate** / **SessionReady**: each side replies with its own
   `HMAC(PeerCredential, ..., transcript)`, proving possession of the shared
   credential in both directions.
4. From the transcript and `PeerCredential`, `SessionKeys(...)` derives two
   independent 32-byte ChaCha20-Poly1305 keys via HKDF — one per direction
   (`quava-session-frames-host-to-peer-v1` / `-peer-to-host-v1`) — so every
   reconnect gets fresh session keys even though the long-term credential
   never changes.

After that, the TCP stream is sealed frame-by-frame: a 4-byte big-endian
length prefix followed by a ChaCha20-Poly1305 ciphertext, with a constant AAD
(`"quava-frame-v1"`) and a nonce built from a strictly incrementing 8-byte
counter per direction. Separate keys per direction rule out reflection
attacks; the monotonic counter rules out replay and reordering.

On top of that encrypted channel, every message is a CBOR envelope
(`{0: version, 1: type, 2: transactionID, 3: payload}`, max 64KB per frame).
Clipboard, notifications, remote input, media, call state, device status,
ping/ring, and SSH all share this one channel and key material — there is no
separate crypto per feature. SSH specifically is tunneled as opaque
`SSHOpen`/`SSHData`/`SSHClose` chunks (32KB each) rather than opening its own
socket.

## File transfer

`libquava/file-transfer/`, `libquava/protocol/constants.go`

File transfer rides the same encrypted session channel as everything else
(clipboard, notifications, SSH) — there is no separate handshake or key
material; a transfer is just more CBOR envelopes on an already-established
secure session. This section covers direct push (host↔phone) only: a sender
announces a file, the receiver accepts or declines, and the bytes move over a
chunked read/write loop. Browsing — the computer opening folders the phone
shares — is the separate lane described under "File browsing" below.

| Message | Type | Notes |
| --- | --- | --- |
| `MessageFTOpen` | `0x3c` | Opens the file-transfer subsystem once per session, not once per file. |
| `MessageFTOpenAck` | `0x3d` | Grants or denies, same shape as every other grant/deny ack below. |
| `MessageFTRead` | `0x3e` | Not part of a push: a browse request reading from an open handle, with its own transaction ID — see "File browsing" below. |
| `MessageFTReadAck` | `0x3f` | |
| `MessageFTWrite` | `0x40` | Carries one push's raw chunks, each with the push's transfer ID (the **FTFilePush** transaction ID). |
| `MessageFTWriteAck` | `0x41` | |
| `MessageFTFileOp` | `0x42` | Filesystem operations for browsing (list, rename, delete, mkdir, ...), not direct push — see "File browsing" below. |
| `MessageFTFileOpAck` | `0x43` | |
| `MessageFTFilePush` | `0x44` | The unsolicited "incoming file, accept?" handshake — once accepted, the bytes travel over the same `FTWrite` path as any other write. |
| `MessageFTFilePushAck` | `0x45` | |
| `MessageFTClose` | `0x46` | Ends the whole file-transfer session (not one transfer — the whole `FTOpen`). |
| `MessageFTCloseAck` | `0x47` | Confirms the peer released its file handle, so the closing side knows it's safe to open a new session rather than racing a still-cleaning-up peer. |
| `MessageFTPause` | `0x48` | Pauses or resumes the transfer in flight. A notification: no ack. |

Payload fields, documented the same way `PairRequest`/`PairChallenge` are
above:

- **FTFilePush**: filename, total size in bytes, an optional MIME type, and
  an optional destination folder (field 3) — only for an upload from the
  phone's explorer into the folder it shows, and honoured only when the phone
  may browse the computer (see "Browsing the computer" below); for any other
  push the rule below holds.
  The filename is a hard security invariant, not a convenience default:
  only its basename is ever trusted — any directory component is stripped —
  and the receiver resolves the real destination itself, with deduplication
  (see below). For an ordinary push that is always the configured
  file-transfer directory: the sender never dictates a path, which
  forecloses path-traversal or writes outside that root. A browse-authorized
  upload (field 3) instead goes into the folder it names, which can be any
  folder the daemon's user can write to — the same reach the phone already
  has through browsing.
- **FTFilePushAck**: `accepted` (bool), `reason` (string, present only when
  declined).
- **FTOpen**: no payload for direct push — opening the subsystem is purely a
  capability check on the receiving end, with nothing for the peer to
  declare. (Browsing does not use it; see "File browsing" below.)
- **FTOpenAck**: `granted` (bool), `reason` (string).
- **FTWrite**: raw chunk bytes. Chunk size is tied to the same
  `SSHDataChunkSize`-sized budget used by SSH tunneling, for the same
  reason — it has to leave room under `DefaultMaxFrameSize` for CBOR overhead
  and the AEAD tag. (**FTRead** is a browse request, not a push chunk; see
  "File browsing" below.)
- **FTWriteAck**: `success` (bool), `reason` (string). A malformed
  **FTWrite** still gets one, negative, so the sender's count of acks stays
  in step.
- **FTClose**: `reason` (string; empty means clean completion).
- **FTCloseAck**: no payload fields beyond the envelope.
- **FTPause**: `paused` (bool); its transaction ID is the transfer's.

The push flow:

1. **FTOpen** / **FTOpenAck**: opens the subsystem, if it isn't open
   already — this only happens once, lazily, before the first push of the
   session, not before every file.
2. **FTFilePush** (sender → receiver): announces one file.
3. **FTFilePushAck** (receiver → sender): accepts or rejects it.
4. **FTWrite** / **FTWriteAck**, once per chunk, until the file is fully
   sent. An empty file has no chunks: it is complete as soon as it is
   accepted.
5. Steps 2–4 repeat for further files without reopening the subsystem.
6. **FTClose** / **FTCloseAck**: ends the whole subsystem, whenever either
   side is done (or after an error partway through a transfer — there is no
   resume, so a broken transfer takes the whole bracket down with it).
   A sender whose push fails after the receiver may have accepted it — a
   chunk ack timing out, the file failing to read, or the file turning out
   shorter or longer than announced — sends **FTClose** so the receiver
   drops its partial file, and starts no other push until the
   **FTCloseAck** arrives (or a bounded wait for it ends).

A sender may keep several chunks unacknowledged. Every **FTWrite** of one
file carries the same transaction ID, so acks are matched to chunks by
order, not by ID: the receiver handles a file's chunks in order and acks each
one, so the Nth **FTWriteAck** answers the Nth chunk. The window must stay
well inside what the receiver queues before it treats a transfer as stalled
(the daemon queues 256 file-transfer messages). Both senders keep 32 chunks
(1 MiB) in flight. While a transfer runs, the Android app also holds a
partial wake lock and a Wi-Fi performance lock: a large file takes minutes,
and with the screen off Android otherwise slows the CPU and puts the radio
into power saving, which throttles the transfer to a crawl.

Either side can pause the transfer in flight with **FTPause**, whichever
way it is going. The sending side stops sending new chunks while paused;
chunks already in flight are still written and acked first, and an ack that
never arrives while that window drains still times the transfer out. Once
the window has drained, nothing is outstanding, so neither side's ack
timeout can fire for the rest of the pause, and either side can resume. An
**FTPause** that arrives before the push it names is installed (it can
overtake the **FTFilePush** still queued behind it) is kept and applied
when the push is accepted. Because
**FTPause** carries the same transaction ID the sender's pending
**FTWriteAck** does, a receiver of it must dispatch it by type before
matching responses by ID. Cancelling is just **FTClose** with reason
`cancelled`: with no resume, there is nothing smaller to cancel, and the
receiving side discards its partial file (the daemon's `.part`, Android's
pending download) either way.

Whether a push even reaches a human is itself configurable: a per-device
`AutoAcceptFT` flag. It governs ordinary pushes into the inbox only: an
upload from the phone's explorer naming its folder (**FTFilePush** field 3)
is governed by `BrowseAllowed` instead (see "Browsing the computer" below),
since a phone allowed to browse can already change those files. Absent
`AutoAcceptFT`, an ordinary push must get a human's
explicit accept/reject before answering `FTFilePushAck` — under a
multi-minute confirmation window, not a heartbeat-length timeout, since a
person has to actually look at their phone. The live confirmation prompt
itself isn't wired up yet: today, a push to a device with `AutoAcceptFT`
unset is simply declined, with a reason that says so, rather than blocking
for a human who has no UI to answer through.

Destination resolution for pushed files is entirely the receiver's call: a
configurable `FileTransferDir` (default `~/quava`; changed from the desktop
app's Files page or `quava files dir`, and taking effect from the next
file), with duplicate filenames resolved by appending " (1)", " (2)", and
so on before the extension rather than overwriting. The daemon writes into
a hidden staging file with a unique name of its own, then publishes it with
an atomic no-replace rename: if the chosen name was taken meanwhile — by
another transfer, from any session, or by another program — it moves on to
the next free name rather than replacing that file. The Android app saves
to `Download/Quava` by default, which needs no permission, or to a folder
the user picks and grants access to through the system folder picker; if
that access is later revoked, files fall back to `Download/Quava`.

### File browsing

`libquava/file-transfer/browse_*.go`, `libquava/session/filetransfer.go`, Android
`BrowseServer.kt`

The phone can share folders with the computer, which mounts them with FUSE
at `<mount folder>/<phone name>` while the phone is connected, so they appear in
any file manager. The mount folder is `~/Phones` by default — under home
because file managers list FUSE mounts in their sidebar only there (or under
`/media`) — and is removed again while no phone is mounted. It can be moved
(`PhoneMountDir`; the desktop app's settings, or `quava files mount-dir`),
but only to a folder the daemon's user owns: quavad runs unprivileged, so a
place like `/mnt` needs a folder created and handed over with `sudo` first. Only folders the user picks on the phone are shared, each
granted through Android's system folder picker; the phone reports how many
it shares in `DeviceStatus` field 15, and the daemon mounts only while that
is above zero. A phone that predates browsing never sends the field, so it
is never sent a browse request it wouldn't understand.

The computer is always the client and the phone always answers. Unlike push
transfers this lane is stateless and concurrent: it needs no **FTOpen**,
many requests can be in flight at once (file managers list folders and read
thumbnails in parallel), each has its own transaction ID, and a failure —
a missing file is routine for a file manager — fails only that request.

| Message | Type | Notes |
|---|---|---|
| `MessageFTFileOp` | `0x42` | Every operation but reading: `roots`, `list`, `stat`, `open`, `create`, `write`, `close`, `mkdir`, `delete`, `rename`, `truncate`. |
| `MessageFTFileOpAck` | `0x43` | The outcome, with the operation's result. |
| `MessageFTRead` | `0x3e` | Reads up to `BrowseChunkSize` (32 KiB) from an open handle. |
| `MessageFTReadAck` | `0x3f` | The bytes; fewer than asked for means the end of the file. |

Request fields (`protocol.BrowseKey*`): `op`, `path`, `handle`, `offset`,
`length`, `data`, `target` (rename), `mode` (`r`, `rw`, `rwt` to truncate),
`size` (truncate). Paths are `/<shared folder>/<path within it>`; the top
level is the list of shared folders and cannot be changed from the computer.
Acks carry `ok`, and on failure a `reason` and a `code` (`notfound`,
`exists`, `notdir`, `isdir`, `notempty`, `denied`, `readonly`,
`crossfolder`, `unsupported`, `busy`, `io`) that the daemon turns into the
matching errno — `crossfolder`, for a rename between two shared folders,
becomes `EXDEV`, so `mv` and file managers copy and delete instead. `rename`
always replaces its target, so the mount answers a no-replace rename
(`RENAME_NOREPLACE`) with `EINVAL`, "flag not supported", rather than
emulating it with a check the phone could race. A positive **FTReadAck**
must carry the bytes (an empty byte string is the end of the file) and no
more than were asked for, and a positive `write` ack a count no larger than
the bytes sent; anything else is a failed request. Handles
belong to the session and close with it. The mount ends with the session,
however it ends: the daemon watches the session itself, not only its
disconnect callback, which a session cancelled from the computer never
reaches.

### Browsing the computer

The same lane runs the other way for the Android app's file explorer: the
phone sends **FTFileOp** and the daemon answers, for `roots` (the home
folder, then `/`), `list`, `stat`, `mkdir`, `rename` (which here refuses to
replace an existing file, atomically, with `exists`), `delete` (field 9,
`recursive`, deletes a folder with its contents), and `pull`, which has the
daemon push the file back as an ordinary transfer — so it gets progress,
pause, cancel and notifications on both sides. `pull` opens the file before
answering, so a file this user can't read fails the request itself. A
listing whose reply would not fit in one frame (`DefaultMaxFrameSize`) is
answered with `ok` false, code `io`, and a reason saying the folder has too
many items, rather than not at all. Uploads go the other way as ordinary pushes naming their folder
(**FTFilePush** field 3). Entries carry Unix permission bits (field 5) for
display. Paths are absolute paths on the computer, and every operation runs
with the daemon user's own permissions.

The phone must be allowed to do this: `BrowseAllowed`, per device, off by
default, set from the desktop app's settings or `quava files browse-on`. It
is checked on every request, so turning it off takes effect mid-browse.

## Storage

`libquava/config/config.go`

A single YAML file at `<user config dir>/quava/config.yaml`, where the user
config dir comes from Go's `os.UserConfigDir()` — `$XDG_CONFIG_HOME` (or
`~/.config`) on Linux, but OS-dependent in general (e.g.
`~/Library/Application Support` on macOS). The directory is created `0700`,
and the file is written `0600` via atomic write-temp-then-rename. It holds the
device's own long-term Ed25519 identity (private and public key, device
name) and a map of paired devices keyed by lowercase hex device ID, each with
the peer's Ed25519 public key, its persisted `PeerCredential`, granted
permissions, and pairing metadata. On load, each stored device ID is checked
against `SHA-256(peer public key)` and key lengths are validated.

## Security notes

- Pairing has forward secrecy (fresh X25519 ephemeral keys each time), but
  reconnecting to an already-paired device does **not** — session keys are
  re-derived from the same persisted `PeerCredential` plus fresh nonces, so a
  disclosed `PeerCredential` compromises every past and future session
  derivable from captured transcripts, not just the one connection.
- `PeerCredential` and the long-term private key are stored as plaintext YAML,
  protected only by Unix file permissions (`0600`) — there is no OS keyring
  integration.
- There's no TLS and no certificates, so there's nothing to pin; trust is
  anchored entirely in the human-verified pairing code plus the identity key
  recorded at that time.
- A peer that only supports protocol version 1 is rejected outright rather
  than falling back to an older/weaker scheme — no silent downgrade.
- Per-feature access (SSH, remote input, clipboard sync, notification sync,
  auto-connect) is gated by boolean flags on the paired-device record in
  `config.go`, checked at the point each feature is used, not by a
  general-purpose permission system.
- There is no rate-limiting or attempt-cap anywhere in the pairing or
  discovery code — a device can be sent unlimited `PairRequest`s or mDNS
  queries. This isn't exploitable to bypass trust (every attempt still needs
  a human to confirm the matching code), but it's worth knowing there's no
  built-in defense against someone spamming pairing requests at a device.
- The file-transfer analogue of the above: an ordinary pushed file's
  destination path is always server-resolved from the configured
  file-transfer directory, never client-supplied — the sender names a file,
  not a path. Only a browse-authorized upload names a folder (see
  **FTFilePush** field 3).
- Browsing reaches only the folders the user picked on the phone: every
  path is resolved under one of those grants by Android's storage access
  framework, so `..` or an absolute path cannot leave them. On the computer
  the mount is visible only to the user running the daemon (no FUSE
  `allow_other`).
- Browsing the computer from the phone reaches everything the daemon's user
  can — like SSH, which is why it is a separate, per-device opt-in
  (`BrowseAllowed`). The daemon refuses to delete `/` or the home folder
  outright — compared by identity, so another name for either through a
  linked folder is refused too, while deleting a link itself only removes
  the link — but nothing narrower: a phone trusted with browsing is trusted
  with the user's files.
