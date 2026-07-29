# Upgrading RelayPrint

Read the notes for the target version before replacing an installed build. Do not reuse a database with an older binary after a migration has completed.

## From 0.2.0-alpha.2 to 0.2.0-alpha.3

This update keeps LAN protocol 3 and existing pairings. Install `0.2.0-alpha.3` on every participating computer. On Windows, remove a remote queue that remains at **Waiting for printer connection**, then install it again from RelayPrint after both computers show online.

The physical Windows printer keeps ownership of color, duplex, and DPI defaults. RelayPrint continues to apply the selected media dimensions and orientation while preventing uniformly black PDF renderer frames from reaching the printer.

## From 0.2.0-alpha.1 to 0.2.0-alpha.2

This update keeps LAN protocol 3 and existing pairing relationships. Install `0.2.0-alpha.2` on every participating computer so printer capabilities, print-ticket handling, and job status remain consistent. Existing remote operating-system queues can remain installed; remove and install a queue again only if the operating system still shows capabilities cached from an older build.

After upgrading, confirm the single RelayPrint version shown below the pairing code. If **Settings → About RelayPrint** reports an incomplete update, quit RelayPrint fully and reinstall the same build on that computer.

## From 0.1.19 to 0.2.0-alpha.1

RelayPrint LAN protocol 3 replaces the earlier plaintext development transport with TLS 1.3, per-installation Ed25519 identities, and pinned peer certificates.

1. Quit RelayPrint on both computers.
2. Install the same `0.2.0-alpha.1` build family on every computer.
3. Start RelayPrint and confirm the RelayPrint version and LAN protocol under **Settings → About RelayPrint → Technical details**.
4. Forget the old relationship on both computers if it is still listed.
5. Pair again with the current six-digit code.
6. Remove and reinstall any remote operating-system queue that still points to an older RelayPrint build.
7. Print and cancel a test document before relying on the upgraded queue.

Pairing credentials from protocol 2 are intentionally revoked during migration. This is a security boundary, not a recoverable compatibility failure.

## Rollback

There is no supported in-place rollback from protocol 3 to protocol 2. Quit RelayPrint, uninstall the newer build, remove its remote queues through the operating system, and use a separately backed-up pre-upgrade data directory only for local development diagnosis. Never copy identity keys or capability tokens between installations.
