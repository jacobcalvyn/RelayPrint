# RelayPrint product architecture brief

## Product contract

Every computer must install RelayPrint. An installation can share multiple local printers, consume printers shared by other installations, or do both at the same time. The owner explicitly chooses which printers are shared and which paired devices may use each printer.

IP addresses are connection metadata, not identity. RelayPrint identifies an installation with a durable device ID and cryptographic identity, and presents the owner label, hostname, current address, and last-seen timestamp separately.

## Runtime boundaries

The Electron application is the control surface. It does not own the LAN listener or print queue. A Go agent owns device identity, discovery, authorization, persistence, queue state, and platform printing adapters. The renderer only reaches privileged operations through a narrow preload bridge and validated main-process IPC.

The desktop app starts the agent as a supervised child process and waits for an explicit readiness record before accepting renderer requests. Packaged builds register the app at login and keep the agent alive when the window is closed, so sharing does not depend on a visible window.

The agent keeps transport handlers in `internal/api`, durable operations in focused `internal/store` files, and application behavior in `internal/pairing`, `internal/catalog`, `internal/jobservice`, `internal/peers`, and `internal/remoteclient`. Discovery candidates cannot replace a paired endpoint until the peer proves possession of its pinned identity. The renderer follows the same boundary: `App.tsx` owns the shell, feature directories own screens, and `app/useAgentState.ts` owns completion-based refresh scheduling.

## Print path

The target print path is:

1. A paired client registers each allowed shared printer with the operating system.
2. Windows uses Microsoft IPP Class Driver; macOS uses CUPS driverless IPP.
3. The operating-system queue submits IPP to a loopback-only RelayPrint bridge. Its queue URL contains device and printer IDs, never a capability token.
4. The bridge retrieves the encrypted capability from local storage and forwards the job to the paired host over TLS 1.3 with public-key pinning.
5. The host authorizes and queues the job, then submits it through the already-installed physical printer driver.

The local physical-printer driver remains the responsibility of the host operating system. RelayPrint must not ship a kernel printer driver.

## Go/no-go spike

Before claiming native-print completion, the implementation must prove all four paths with a real or certified virtual printer:

- Windows client to Windows host.
- Windows client to macOS host.
- macOS client to Windows host.
- macOS client to macOS host.

Each path must cover discovery, OS printer registration, capability query, print, queue observation, cancel, host restart, sleep/resume, client reconnect, upgrade, uninstall, and forget-device behavior. The current vertical slice supplies the control plane, IPP Everywhere data plane, pinned TLS transport, capability-token authorization, and native queue registration adapters. Protocol 3 changed the transport and queue endpoint, so every row must be qualified again from signed release artifacts. See `docs/release-qualification.md`; no row is release-qualified yet.

`npm run test:integration` exercises the in-process host/client control plane, including catalog updates after pairing. It is regression evidence only and does not qualify any physical-machine row.
