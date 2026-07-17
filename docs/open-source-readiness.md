# Open-source readiness

Status: source published at [github.com/jacobcalvyn/RelayPrint](https://github.com/jacobcalvyn/RelayPrint). This is not approval for a public binary release.

## Publication safeguards

- Apache License 2.0, NOTICE, contribution guide, fork guide, security policy, and code of conduct are present.
- Development builds use `RelayPrint Development` or `RELAYPRINT_USER_DATA_DIR`, protecting installed RelayPrint state from source builds and forks.
- GitHub CI, CodeQL, Dependabot, issue forms, and the pull request template are present. Third-party actions are pinned to immutable commit SHAs and workflow permissions are minimal.
- `.gitignore`, `.gitattributes`, `.editorconfig`, and `npm run check:public` exclude or detect common runtime data, credentials, signing files, logs, generated binaries, and local tooling artifacts.
- The documented contributor baseline matches the dependency baseline: Node.js 22.12 or newer and Go 1.25.12 or newer.

## Verification evidence

Local verification performed on 2026-07-17:

- `npm run verify`: passed with Node.js 24.14.0 and Go 1.25.12.
- Go test packages: passed.
- UI tests: 15 files and 55 tests passed.
- Electron renderer, main process, and Go agent build: passed.
- `npm audit`: 0 vulnerabilities across 491 dependencies.
- `govulncheck`: 0 vulnerabilities in RelayPrint code and 0 in imported packages.
- `actionlint`: all GitHub Actions workflows passed validation.
- `license-checker --excludePrivatePackages`: no unknown or unlicensed third-party packages. The two private RelayPrint workspaces declare Apache-2.0 in their package manifests.

`govulncheck` reports one module-only advisory for the unmaintained `golang.org/x/crypto/openpgp` package. RelayPrint does not import that package, no vulnerable symbol is reachable, and the advisory has no fixed module version. Continue monitoring it through Dependabot and future dependency upgrades.

Dependency licenses are permissive or attribution-based, including MIT, ISC, BSD, Apache-2.0, BlueOak, Python-2.0, CC-BY-4.0, 0BSD, and WTFPL variants. `THIRD_PARTY_NOTICES.txt` is generated from the installed locked npm tree and the compiled Go dependency graph, then packaged with each installer.

## Repository status

- The repository is public under `jacobcalvyn/RelayPrint`, with `main` as the default branch.
- The initial commit excludes generated binaries, runtime databases, logs, browser artifacts, and local configuration.
- Private vulnerability reporting, secret scanning, push protection, dependency alerts, and automated security updates are enabled.
- CI and CodeQL pass on GitHub for Windows, macOS, Linux, Go, and JavaScript/TypeScript.
- `main` branch protection requires those five checks, up-to-date branches, pull requests, and resolved conversations. Administrators are not enforced so maintainers retain an emergency bypass.

No public installer, release, or release tag has been created.

## Public binary release gates

The protocol and release automation foundations are present. The following still require maintainer credentials or physical release-candidate evidence before official installers are published:

- A successful tag-only Developer ID signing, notarization, and stapling run on macOS.
- A successful tag-only Authenticode signing and timestamping run on Windows.
- Protected `v*` tag creation plus reviewed `release-signing` and `release-publish` environments, with signing material stored only as environment secrets.
- SHA-256, SPDX SBOM, and GitHub provenance artifacts produced for that exact tag.
- Complete real-machine host/client validation across supported Windows and macOS combinations.
- Release notes that disclose incomplete qualification rows and the trusted-LAN pairing boundary.

Manual updates through GitHub Releases are the alpha policy. A secure signature-verifying auto-updater is not enabled, and `.blockmap` files are intentionally not published.

See [`security-model.md`](security-model.md) for protocol details and [`../README.md`](../README.md) for the current runtime milestone.
