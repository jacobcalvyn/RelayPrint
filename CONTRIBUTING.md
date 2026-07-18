# Contributing to RelayPrint

RelayPrint welcomes focused bug fixes, tests, documentation, and design proposals. The project is still alpha, so changes to discovery, pairing, authorization, spooling, or native printer integration must preserve the security model and include evidence from the affected operating systems.

## Development setup

Requirements:

- Node.js 22.12 or newer
- Go 1.25.12 or newer
- macOS or Windows for real desktop and printer validation

Install the exact JavaScript dependency set and run the complete local gate:

```bash
npm ci
npm run verify
```

Source builds use `RelayPrint Development` instead of the installed application's data directory. Use `RELAYPRINT_USER_DATA_DIR` when separate development instances need independent identities and databases.

## Change requirements

- Keep code, comments, documentation, tests, issues, and pull requests in English.
- Keep pull requests small enough to review and explain the user-visible behavior.
- Add or update tests for every behavior change.
- Update the security model when trust boundaries, credentials, discovery, pairing, or print transport change.
- Add user-visible changes to the `Unreleased` section of `CHANGELOG.md`; release preparation moves them into the exact package version.
- Label pull requests with the release-note category and platform impact. Use `skip-changelog` only for changes with no user, operator, security, or compatibility impact.
- Never commit logs, databases, spool files, credentials, signing material, local network identifiers, or generated installers.
- Use `npm ci`; do not hand-edit lockfiles.

Network and printer changes should include a validation table in the pull request:

| Host | Client | Discovery | Pairing | Install queue | Print | Cancel |
| --- | --- | --- | --- | --- | --- | --- |
| OS and version | OS and version | Result | Result | Result | Result | Result |

If hardware was unavailable, state that clearly. A compile-only result is not proof that a physical print path works.

## Pull requests

Before opening a pull request:

1. Run `npm run verify` from a clean dependency install.
2. Review the diff for secrets, logs, local paths, and generated binaries.
3. Document user-visible changes and remaining limitations.
4. Link an issue when the change affects architecture or product behavior.

By submitting a contribution, you agree that it is licensed under the Apache License 2.0 as described in [`LICENSE`](LICENSE).
