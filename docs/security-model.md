# Security model

## Trust model

- LAN membership is not authorization.
- Discovery records are untrusted hints.
- UDP multicast and subnet-scan candidates are verified against the source IP's RelayPrint identity endpoint before storage.
- A device must be explicitly paired with the host's short-lived code before it can print.
- Permissions are granted per device and per printer.
- IP addresses must never be used as a durable identity.

## Desktop boundary

- Electron renderers run sandboxed with context isolation enabled.
- Node integration is disabled.
- The preload bridge exposes one validated request API.
- Main-process IPC rejects unknown methods, paths, and senders.
- The Go control API binds to loopback and requires a random bearer token emitted only through the supervised process channel.
- On Windows, a separate loopback-only print bridge uses an independent random bearer token. It accepts only regular PDF files whose resolved path is inside RelayPrint's private spool directory, verifies the requested installed printer, serializes rendering, and never exposes the token to the renderer.

## Network boundary

The current development milestone uses unencrypted LAN HTTP with high-entropy capability tokens embedded in printer-specific IPP URIs. This is functional on a trusted LAN but is not acceptable for a public release because a hostile LAN participant can observe traffic. Production must use TLS with certificate pinning established during pairing. Shared secrets and private keys must also move to Keychain on macOS and Credential Manager/DPAPI on Windows.

Pairing uses a six-digit human-verifiable code that rotates immediately after success. A successful pairing creates separate capability tokens for every shared printer. Blocking a device revokes those grants.

Discovery and authorization are separate persisted states. A verified discovery record cannot be promoted through the device-access endpoint; only the pairing endpoint can complete the discovered-to-allowed transition after validating the current code. Access controls can block or restore only previously paired devices.

Blocking retains the device identity but revokes its local printer grants. Forgetting additionally removes local remote-printer metadata, RelayPrint-installed operating-system queues, related local jobs, and the local device record. Pairing state is not yet synchronized bidirectionally, so users must forget the relationship on both computers for complete mutual removal.

Discovery advertisements contain device identity and the active RelayPrint port, not printer metadata, pairing codes, capability tokens, print jobs, or document data. Printer metadata is exposed only after pairing and is filtered by per-printer grants.

The Windows firewall rules apply on Domain, Private, and Public categories because Windows frequently classifies an otherwise valid local Wi-Fi network as Public. The rules remain inbound-only, executable-specific, and restricted to `LocalSubnet`; they do not expose RelayPrint to the internet. A hostile peer on the same public LAN can still observe the current unencrypted development protocol, which is why TLS pinning remains a release blocker.

macOS Local Network access is a per-application TCC decision. RelayPrint can open System Settings or reset its own stored decision so the operating system prompts again, but it cannot approve that prompt or inherit another application's permission. Public macOS builds must use a stable Developer ID signature; local ad-hoc rebuilds can receive a different code identity and may need the in-app reset flow during testing.

## Print data

- Spool files use owner-only filesystem permissions.
- Document names from other users are hidden from non-owner clients.
- Completed spool data is deleted immediately unless a short retry retention is configured.
- File type, file size, job count, and concurrency are bounded before parsing or rendering.
- Windows accepts PDF only until another document renderer is implemented and validated. The bridge renders in a hidden sandboxed Electron window; native job status and cancellation use Winspool rather than shell file associations.
