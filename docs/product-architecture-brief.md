# RelayPrint product architecture brief

## Product contract

Every computer must install RelayPrint. An installation can share multiple local printers, consume printers shared by other installations, or do both at the same time. The owner explicitly chooses which printers are shared and which paired devices may use each printer.

IP addresses are connection metadata, not identity. RelayPrint identifies an installation with a durable device ID and cryptographic identity, and presents the owner label, hostname, current address, and last-seen timestamp separately.

## Runtime boundaries

The Electron application is the control surface. It does not own the LAN listener or print queue. A Go agent owns device identity, discovery, authorization, persistence, queue state, and platform printing adapters. The renderer only reaches privileged operations through a narrow preload bridge and validated main-process IPC.

The development build starts the agent as a supervised child process and waits for an explicit readiness record before accepting renderer requests. Production installers will register the same agent as a login/background service so sharing does not depend on an open window.

## Print path

The target print path is:

1. A paired client registers each allowed shared printer with the operating system.
2. Windows uses Microsoft IPP Class Driver; macOS uses CUPS driverless IPP.
3. The client sends an IPP job carrying a per-device, per-printer capability token to the owning RelayPrint agent.
4. The host authorizes and queues the job.
5. The host submits it through the already-installed physical printer driver.

The local physical-printer driver remains the responsibility of the host operating system. RelayPrint must not ship a kernel printer driver.

## Go/no-go spike

Before claiming native-print completion, the implementation must prove all four paths with a real or certified virtual printer:

- Windows client to Windows host.
- Windows client to macOS host.
- macOS client to Windows host.
- macOS client to macOS host.

Each path must cover discovery, OS printer registration, capability query, print, queue observation, cancel, host restart, and client reconnect. The current vertical slice supplies the control plane, IPP Everywhere data plane, capability-token authorization, and native queue registration adapters. macOS-to-macOS driverless registration is proven. The remaining three operating-system combinations, physical print/cancel behavior, reconnect behavior, and signed installer lifecycle remain gated release work.
