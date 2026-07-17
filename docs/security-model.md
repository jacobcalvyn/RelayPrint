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

LAN API and print traffic use TLS 1.3 with a unique self-signed certificate derived from each installation's Ed25519 identity. Discovery remains plaintext and carries only public identity metadata and the service port. UDP and mDNS candidates are verified over TLS before display. After pairing, clients pin the peer's Ed25519 public key and reject a changed certificate key instead of accepting it silently.

Operating-system queues connect only to the stable loopback IPP proxy at `127.0.0.1:53845`. The proxy retrieves an encrypted capability from local storage and forwards IPP to the host through the pinned TLS client. It decodes bounded IPP responses and rewrites capability-bearing host URI attributes back to the stable loopback URI before returning them. Capability tokens therefore do not appear in operating-system queue URLs or proxied IPP responses. The Ed25519 private key, catalog tokens, printer capabilities, and remote printer capabilities are encrypted in SQLite with an AES-GCM master key stored through macOS Security.framework Keychain APIs or protected with Windows DPAPI.

Protocol-2 pairings are intentionally revoked when the database migrates to protocol 3. Installed queue names are retained, but users must pair again before those queues can be rebound to the loopback proxy.

Pairing uses a six-digit human-verifiable code that rotates immediately after success. A successful pairing creates separate capability tokens for every shared printer. Blocking a device revokes those grants. The code is not a password-authenticated key exchange, so an active relay during initial pairing remains a residual risk on hostile LANs.

Discovery and authorization are separate persisted states. A verified discovery record cannot be promoted through the device-access endpoint; only the pairing endpoint can complete the discovered-to-allowed transition after validating the current code. Access controls can block or restore only previously paired devices.

Blocking retains the device identity but revokes its local printer grants. Forgetting additionally removes local remote-printer metadata, RelayPrint-installed operating-system queues, related local jobs, and the local device record. Pairing state is not yet synchronized bidirectionally, so users must forget the relationship on both computers for complete mutual removal.

Discovery advertisements contain device identity and the active RelayPrint port, not printer metadata, pairing codes, capability tokens, print jobs, or document data. Printer metadata is exposed only after pairing and is filtered by per-printer grants.

The Windows firewall rules apply on Domain, Private, and Public categories because Windows frequently classifies an otherwise valid local Wi-Fi network as Public. The rules remain inbound-only, executable-specific, and restricted to `LocalSubnet`; they do not expose RelayPrint to the internet. TLS protects content from passive observation, but discovery traffic and the initial short-code pairing ceremony still assume a trusted local network.

macOS Local Network access is a per-application TCC decision. RelayPrint can open System Settings or reset its own stored decision so the operating system prompts again, but it cannot approve that prompt or inherit another application's permission. Public macOS builds must use a stable Developer ID signature; local ad-hoc rebuilds can receive a different code identity and may need the in-app reset flow during testing.

## Print data

- Spool files use owner-only filesystem permissions.
- Document names from other users are hidden from non-owner clients.
- Completed spool data is deleted immediately unless a short retry retention is configured.
- File type, file size, job count, and concurrency are bounded before parsing or rendering.
- Windows accepts PDF only until another document renderer is implemented and validated. The bridge renders in a hidden sandboxed Electron window; native job status and cancellation use Winspool rather than shell file associations.
