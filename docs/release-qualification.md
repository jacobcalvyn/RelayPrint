# Release qualification

RelayPrint binaries are not release-qualified until every row below is completed on physical machines using the exact signed artifacts produced by the tagged GitHub Actions run. Compile-only, simulated, and physical results must be labeled separately.

Run `npm run test:integration` before the physical matrix. This deterministic harness validates host/client control-plane behavior without network or printer hardware, so its result must be recorded as simulated evidence only.

| Host | Client | Status | Evidence owner |
| --- | --- | --- | --- |
| Windows x64 | Windows x64 | Not run | — |
| Windows x64 | macOS arm64 | Not run | — |
| macOS arm64 | Windows x64 | Not run | — |
| macOS arm64 | macOS arm64 | Not run | — |

## Required scenario checklist

Run this checklist for each host/client row and record OS versions, app version, printer models, network type, result, and sanitized evidence:

- Automatic discovery and manual private-IP fallback.
- Pairing, certificate pin persistence, and certificate-change rejection.
- Share and discover two printers without pairing again.
- Install and remove each operating-system queue.
- Print and cancel a real job on each printer.
- App restart, operating-system restart, and sign-in auto-start.
- Display sleep, system sleep, resume, and network reconnection.
- Upgrade from the previous supported build, including the documented protocol-3 re-pairing migration.
- Forget device from both computers.
- Uninstall, reinstall, and removal of any remaining RelayPrint queues.

## Release gate

A release owner must confirm that `npm run verify`, release-package verification, signature checks, notarization, SHA-256 checksums, SPDX SBOM generation, and GitHub artifact attestations succeeded for the same tag. Any failed or unavailable scenario must appear in the GitHub pre-release notes as a known limitation.

Before enabling the workflow, configure these GitHub-hosted controls:

- Protect `v*` tags with a ruleset that limits tag creation, update, and deletion to release maintainers.
- Enable immutable releases only after a dry run confirms the draft contains every signed asset, checksum, SBOM, attestation, and final release note; published assets must never be replaced in place.
- Create a `release-signing` environment with required reviewers. Store `MAC_CERTIFICATE`, `MAC_CERTIFICATE_PASSWORD`, `APPLE_API_KEY`, `APPLE_API_KEY_ID`, `APPLE_API_ISSUER`, `WIN_CERTIFICATE`, and `WIN_CERTIFICATE_PASSWORD` only as environment secrets; remove repository-level duplicates.
- Create a separately reviewed `release-publish` environment for the final GitHub release job.
- Use an exact prerelease SemVer in both package manifests and the tag, such as `0.2.0-alpha.1` and `v0.2.0-alpha.1`. Stable versions and tags outside protected `main` fail before signing.
- Require an exact matching section in `CHANGELOG.md`; `scripts/generate-release-notes.mjs` turns it into the user-facing release preface and GitHub appends categorized pull requests using `.github/release.yml`.

The workflow intentionally remains unusable for a signed public release until those environments and tag protections exist.
