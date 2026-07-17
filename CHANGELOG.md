# Changelog

All notable user-visible changes to RelayPrint will be documented in this file. The project follows [Semantic Versioning](https://semver.org/) while it is in alpha development.

## [Unreleased]

### Added

- Public-release compliance documents and packaged legal notices.
- Release verification, checksum, SBOM, and provenance foundations.
- TLS 1.3 LAN transport with RelayPrint public-key pinning and a stable loopback IPP proxy.
- Keychain-backed secrets on macOS and DPAPI-protected secrets on Windows.
- Tag-only signed and notarized pre-release workflow plus a physical-machine qualification matrix.

### Security

- Capability tokens and the Ed25519 identity private key are encrypted before storage in SQLite.
- Protocol-2 pairings are revoked during the protocol-3 migration and must be paired again.

## [0.1.19] - 2026-07-16

### Added

- Runnable Windows and macOS LAN printer-sharing vertical slice with discovery, pairing, native queue installation, queue visibility, printing, and cancellation.

### Security

- Hardened pairing, discovery, printer identity, renderer-to-agent file access, IPP resource limits, grant revocation, and queue authorization.

### Known limitations

- This version is source-only alpha software and is not an approved public binary release.
- The LAN data plane is not suitable for hostile or untrusted networks.
- Public installer signing, release provenance, and the complete real-machine validation matrix are not complete.
