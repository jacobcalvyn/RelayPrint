# Forking RelayPrint

This guide is for GitHub repository forks and local source clones.

## Safe local isolation

Development builds store identity, pairing relationships, settings, logs, spool files, and SQLite data under `RelayPrint Development`. They do not use the `RelayPrint` directory reserved for installed builds.

Set an explicit path when running multiple source instances:

```bash
RELAYPRINT_USER_DATA_DIR=/absolute/path/to/relayprint-instance-a npm run dev
```

Use a unique directory for each instance. Do not point development builds at an installed RelayPrint data directory.

## Fork checklist

1. Create a GitHub fork, then clone your fork locally.
2. Run `npm ci` and `npm run verify` before changing code.
3. Keep runtime data, logs, spool files, built agents, installers, and signing keys outside version control.
4. Use test printers and trusted private networks; TLS protects paired traffic, but the initial short-code pairing ceremony is not a PAKE.
5. Make it clear when distributed builds are unofficial and are not signed or supported by the upstream project.

The Apache License 2.0 permits modification and redistribution under its terms. It does not grant trademark rights. Forks may describe their origin accurately, but should not imply that unofficial binaries are upstream releases.

## Updating a fork

Add the upstream repository as a separate remote, then fetch and merge or rebase intentionally:

```bash
git remote add upstream https://github.com/jacobcalvyn/RelayPrint.git
git fetch upstream
```

Never place GitHub tokens, signing credentials, or release secrets in remote URLs, source files, issue attachments, or CI logs.
