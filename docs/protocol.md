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
