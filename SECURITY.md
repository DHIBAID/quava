# Security Policy

Quava pairs a phone and a computer over the local network and then trusts
that pairing for remote input, clipboard sync, notifications, and an SSH
tunnel — see `docs/protocol.md` for exactly how discovery, pairing, and the
encrypted session work. Because that's custom authenticated-key-exchange
code rather than off-the-shelf TLS, please report anything you find there
privately rather than as a public issue.

## Supported versions

Quava is pre-1.0 and under active development by a single maintainer. Only
the latest tagged release and the `main` branch are supported; please update
before reporting if you're not already on the latest release.

## Reporting a vulnerability

Preferred: open a
[GitHub Security Advisory](https://github.com/DHIBAID/quava/security/advisories/new)
for this repository. This keeps the report private between you and the
maintainer until a fix is ready.

If that's not usable for you, reach the maintainer directly: GitHub
[@DHIBAID](https://github.com/DHIBAID) or Discord
[@dhibaid](https://discord.com/users/488667938484912129).

Please don't open a public issue for a security problem — see
[Scope](#scope) below for what counts.

When reporting, include:

- What component is affected (daemon, CLI, Linux GUI, Android app) and the
  version/commit.
- Steps to reproduce, or a proof of concept if you have one.
- What you think the impact is (e.g. "lets an unpaired device read
  clipboard traffic," not just "crash").

## What to expect

This is a one-person project, so response times won't match a company's SLA,
but security reports get priority over everything else. Expect an
acknowledgment within a few days. Once a fix is ready, it'll ship in a
release and you'll be credited in the advisory (unless you'd rather stay
anonymous) — just say so in your report.

## Scope

In scope:

- The pairing and session protocol (`daemon/libquava/{discovery,pairing,crypto,protocol,session}`)
  — spoofing, impersonation, replay, downgrade, or any way to bypass the
  human-verified pairing code.
- Local privilege boundaries: the daemon's Unix socket, config file
  permissions, `uinput` access, the SSH tunnel.
- The Android and Linux GUI apps' handling of paired-device trust and
  permissions (notification access, remote input, clipboard).

Out of scope:

- Attacks that require physical access to an already-unlocked device.
- Denial of service against a device on the same LAN segment (anyone on the
  LAN can already flood mDNS traffic; this isn't specific to Quava).
- Vulnerabilities in dependencies that are already publicly disclosed
  upstream — report those to the dependency's own project instead, though a
  heads-up is still welcome.
