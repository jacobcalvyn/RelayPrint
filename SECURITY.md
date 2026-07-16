# Security policy

## Supported versions

RelayPrint is pre-release software. Security fixes are applied on a best-effort basis to the current default branch. Packaged alpha builds do not receive a guaranteed support window.

The current LAN protocol uses unencrypted HTTP. Use RelayPrint only on a trusted private network until TLS pinning and operating-system credential storage are implemented. See [`docs/security-model.md`](docs/security-model.md) for the current trust boundaries and known release blockers.

## Reporting a vulnerability

Do not disclose vulnerabilities, exploit details, credentials, pairing data, print documents, or unsanitized logs in a public issue.

After this repository enables GitHub private vulnerability reporting, use **Security → Report a vulnerability**. Before that is available, contact the maintainer through a private channel listed on their GitHub profile. If no private channel is available, open a public issue containing only a request for private security contact and no vulnerability details.

Include the affected version or commit, operating systems, impact, reproduction steps, and a minimal proof of concept when safe. Remove hostnames, IP addresses, device IDs, capability tokens, pairing codes, document names, and document contents from supporting material.

The project will acknowledge a complete report, validate impact, coordinate a fix, and credit reporters who want attribution. Do not access data or devices you do not own, degrade shared networks, or publish details before a fix has been made available.
