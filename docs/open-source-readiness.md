# Open-source readiness

Status: source published at [github.com/jacobcalvyn/RelayPrint](https://github.com/jacobcalvyn/RelayPrint). This is not approval for a public binary release.

## Publication safeguards

- Apache License 2.0, NOTICE, contribution guide, fork guide, security policy, and code of conduct are present.
- Development builds use `RelayPrint Development` or `RELAYPRINT_USER_DATA_DIR`, protecting installed RelayPrint state from source builds and forks.
- GitHub CI, CodeQL, Dependabot, issue forms, and the pull request template are present. Third-party actions are pinned to immutable commit SHAs and workflow permissions are minimal.
- `.gitignore`, `.gitattributes`, `.editorconfig`, and `npm run check:public` exclude or detect common runtime data, credentials, signing files, logs, generated binaries, and local tooling artifacts.
- The documented contributor baseline matches the dependency baseline: Node.js 22.12 or newer and Go 1.25 or newer.

## Verification evidence

Local verification performed on 2026-07-16:

- `npm run verify`: passed with Node.js 22.22.2 and Go 1.25.12.
- Go test packages: passed.
- UI tests: 14 files and 49 tests passed.
- Electron renderer, main process, and Go agent build: passed.
- `npm audit`: 0 vulnerabilities across 491 dependencies.
- `govulncheck`: 0 vulnerabilities in RelayPrint code and 0 in imported packages.
- `actionlint`: both GitHub Actions workflows passed validation.
- `license-checker --excludePrivatePackages`: no unknown or unlicensed third-party packages. The two private RelayPrint workspaces declare Apache-2.0 in their package manifests.

`govulncheck` reports one module-only advisory for the unmaintained `golang.org/x/crypto/openpgp` package. RelayPrint does not import that package, no vulnerable symbol is reachable, and the advisory has no fixed module version. Continue monitoring it through Dependabot and future dependency upgrades.

Dependency licenses are permissive or attribution-based, including MIT, ISC, BSD, Apache-2.0, BlueOak, Python-2.0, CC-BY-4.0, 0BSD, and WTFPL variants. Before distributing public installers, generate and ship a complete third-party attribution bundle rather than relying only on this source-level audit.

## Repository status

- The repository is public under `jacobcalvyn/RelayPrint`, with `main` as the default branch.
- The initial commit excludes generated binaries, runtime databases, logs, browser artifacts, and local configuration.
- Private vulnerability reporting, secret scanning, push protection, dependency alerts, and automated security updates are enabled.
- CI and CodeQL pass on GitHub for Windows, macOS, Linux, Go, and JavaScript/TypeScript.
- `main` branch protection requires those five checks, up-to-date branches, pull requests, and resolved conversations. Administrators are not enforced so maintainers retain an emergency bypass.

No public installer, release, or release tag has been created.

## Public binary release blockers

The source tree can be reviewed for publication before the application is safe for broad binary distribution. The following remain blockers for official installers:

- TLS with certificate pinning established during pairing.
- Keychain and Windows credential-vault storage for long-lived secrets.
- Developer ID signing and notarization on macOS.
- Authenticode signing on Windows.
- Secure updater and release provenance.
- Complete real-machine host/client validation across supported Windows and macOS combinations.
- Generated third-party license and attribution material bundled with installers.

See [`security-model.md`](security-model.md) for protocol details and [`../README.md`](../README.md) for the current runtime milestone.
