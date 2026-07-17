# Privacy

RelayPrint is a local-first application. It does not include analytics, advertising, telemetry, cloud accounts, or automatic diagnostic uploads.

## Data processed locally

RelayPrint stores a device identity, paired-device records, printer metadata, queue metadata, preferences, and bounded diagnostic logs on each computer. Print documents are transferred only between explicitly paired RelayPrint computers on the same local network and are temporarily spooled by the printer host.

Identity private keys and remote capability tokens are encrypted at rest using a master key protected by macOS Keychain or Windows DPAPI. This protects copied application data, but it does not protect an already-compromised signed-in operating-system account.

The printer host can see the submitting device, document name, and queue state for jobs sent to its printers. Other clients cannot see another client's document names or job details.

## Retention and deletion

Completed spool files are deleted after submission finishes. Diagnostic logs rotate at 5 MiB with three backups per process. Removing a remote printer deletes its operating-system queue but does not remove pairing. **Forget** removes the local relationship, related remote-printer metadata, RelayPrint-installed queues, and related local jobs. Complete mutual removal requires forgetting the relationship on both computers.

Uninstalling RelayPrint may leave its application-data and diagnostic-log directories so that an accidental reinstall does not silently destroy configuration. Users can remove those directories manually after quitting RelayPrint.

## Diagnostics and support

Logs contain operational identifiers, LAN addresses, process information, status codes, and error messages. They do not intentionally contain pairing codes, capability tokens, authorization headers, document contents, request bodies, document names, or private spool paths. Treat diagnostic bundles as private and redact local identifiers before sharing them.

RelayPrint never sends logs automatically. A user must explicitly collect and share a diagnostic bundle.

## Network security

Only use a release according to the trust-boundary warning and supported-network guidance in the release notes and [`docs/security-model.md`](docs/security-model.md). A paired printer host processes documents supplied by its approved clients.

## Changes

Material privacy changes will be documented in the changelog and release notes. Features that send data outside the local network must be opt-in and documented before release.
