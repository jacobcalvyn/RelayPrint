# Versioning Policy

RelayPrint follows Semantic Versioning for the desktop application, bundled Go agent, persisted state, and LAN protocol as one release unit.

## Release identifiers

- `0.2.0-alpha.3` is the current unstable public test line.
- `alpha.2`, `alpha.3`, and later identifiers are new immutable builds; published assets are never replaced in place.
- A patch release, such as `0.2.1`, contains backward-compatible fixes.
- A minor release, such as `0.3.0`, may add features or require an explicitly documented alpha migration.
- `1.0.0` will define the first stable compatibility promise.

Changes that invalidate pairings, alter the database incompatibly, or change the LAN protocol must increment at least the minor version while the project is below `1.0.0`. They must also update `UPGRADING.md`, `CHANGELOG.md`, and the physical qualification matrix.

## Build identity

The root package manifest is the release-version source. The desktop package and lockfile must match it, and the bundled agent receives that version plus the source commit during the build. RelayPrint presents one product version to users. The bundled agent version, commit, platform, architecture, and LAN protocol remain available as technical diagnostics and trigger an update warning if the desktop and agent versions differ.

Tags use the exact form `v<version>`, for example `v0.2.0-alpha.3`. A tag must identify a commit on protected `main`. Dirty, unknown, or mismatched agent builds cannot pass release verification.

## Release support

Only GitHub Releases are distribution points for official binaries. Alpha releases are supported on a best-effort basis and are not automatically promoted to stable. Each release documents tested host/client combinations, upgrade requirements, known limitations, checksums, and provenance.
