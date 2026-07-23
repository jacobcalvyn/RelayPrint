# Changelog

All notable user-visible changes to RelayPrint will be documented in this file. The project follows [Semantic Versioning](https://semver.org/) while it is in alpha development.

## [Unreleased]

### Fixed

- macOS Local Network recovery now opens the operating-system privacy settings instead of invoking an unsupported `tccutil` reset, and local test packages receive a valid ad-hoc application signature.
- LAN discovery now rebuilds its UDP, mDNS, and bounded subnet-scan plan when the active interface address changes, reports aggregate discovery outages accurately, and rate-limits repeated announcement diagnostics.
- Remote printer installation now translates secure `ipps://` capability URIs returned over pinned HTTPS into the stable loopback queue URI, while rejecting partial or unencodable IPP responses.
- Remote print jobs now preserve the host driver's media size, orientation, color, duplex, and resolution profile through IPP, durable queue storage, and the native Windows or CUPS submission path.
- Windows printing no longer combines Electron's mutually exclusive custom and default page-size options, and newly failed jobs remain visible until the user opens print history or dismisses the alert.

## [0.2.0-alpha.1] - 2026-07-18

### Added

- Public-release compliance documents and packaged legal notices.
- Release verification, checksum, SBOM, and provenance foundations.
- TLS 1.3 LAN transport with RelayPrint public-key pinning and a stable loopback IPP proxy.
- Keychain-backed secrets on macOS and DPAPI-protected secrets on Windows.
- Tag-only signed and notarized pre-release workflow plus a physical-machine qualification matrix.
- Visible application, agent, source-build, platform, architecture, and LAN-protocol identity in Settings and diagnostic logs.
- Recovery actions for renderer failures and operating-system startup registration.

### Changed

- Remote catalog synchronization uses per-peer backoff, deduplicated failure logging, and an explicit reconnection state after authorization is revoked.
- Windows remote queue installation performs spooler and IPP preflight checks, verifies the resulting queue, and returns stable actionable error codes.

### Security

- Capability tokens and the Ed25519 identity private key are encrypted before storage in SQLite.
- Protocol-2 pairings are revoked during the protocol-3 migration and must be paired again.

### Compatibility

- All computers must run protocol 3 and must be paired again after upgrading from `0.1.19`.
- Existing protocol-2 remote queues should be removed and installed again.

### Qualification

- Automated Go, Vitest, integration, packaging-metadata, and cross-platform compile gates are required.
- The physical Windows/macOS host-client matrix remains a release-owner gate and must be reported in the GitHub pre-release notes.

### Known limitations

- This remains alpha software for trusted private LANs.
- Public binaries require maintainer-owned Apple and Windows signing credentials and must not be published from a local dirty build.

## [0.1.19] - 2026-07-16

### Added

- Runnable Windows and macOS LAN printer-sharing vertical slice with discovery, pairing, native queue installation, queue visibility, printing, and cancellation.

### Security

- Hardened pairing, discovery, printer identity, renderer-to-agent file access, IPP resource limits, grant revocation, and queue authorization.

### Known limitations

- This version is source-only alpha software and is not an approved public binary release.
- The LAN data plane is not suitable for hostile or untrusted networks.
- Public installer signing, release provenance, and the complete real-machine validation matrix are not complete.
