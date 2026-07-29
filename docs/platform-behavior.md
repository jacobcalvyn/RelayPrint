# Platform behavior

## Must stay the same

- Device, printer, job, and permission semantics.
- Owner-controlled printer sharing and pairing-code authorization.
- Navigation labels and status vocabulary.
- Queue privacy rules and audit events.

## Must differ

- Windows keeps the current desktop process in the notification-area tray after its window closes, uses Microsoft IPP Class Driver, and opens the native Printers settings surface. Explicit **Quit RelayPrint** stops the supervised agent.
- macOS follows normal Dock window behavior: closing the window leaves the application and supervised agent active, while explicit Quit stops both. Printer queues use CUPS and settings open in the native Printers & Scanners surface.
- Menus, keyboard modifiers, settings entry points, dialogs, and window controls follow each platform convention.

## Context-dependent

- The operating system exclusively owns default-printer policy. RelayPrint does not read, display, or mutate that preference.
- Physical-printer capabilities depend on the host driver. RelayPrint exposes only capabilities verified through the active print path.
- RelayPrint snapshots the host driver's paper sizes and print defaults. IPP job attributes are validated against that snapshot and stored with the job. CUPS receives the validated media, orientation, color, duplex, and resolution options. On Windows, Electron receives media and orientation while the physical queue owns its current color, duplex, and DPI defaults; only those defaults are advertised to clients because forcing vendor raster controls has produced invalid output. A custom `media-col` is accepted only with bounded, valid dimensions; malformed or unsupported settings fail instead of silently falling back.
- macOS does not expose a simple public API that returns the Local Network toggle as a definitive boolean. RelayPrint therefore combines the declared Bonjour service, an application-process permission trigger, a source-bound runtime multicast self-check, each discovery method's lifecycle, and real peer traffic. Self-discovery is ignored as permission evidence; inbound traffic proves hosting only; recent outbound traffic proves the client path. A denied Local Network permission cannot be granted or reset to an undetermined state by the app and requires explicit user action in System Settings. RelayPrint opens that privacy surface and then lets the user run **Check again**.
- Windows reports the active network category, whether both RelayPrint inbound application rules are enabled, and whether the current agent process owns the expected TCP listener. The installer scopes those rules to the RelayPrint agent executable and `LocalSubnet` remote addresses on every Windows profile, including `Public`. This matches the application's LAN pairing model without changing the operating system's selected network category.
- Windows hosts advertise PDF as their print document format. The Go agent sends a spooled PDF through an authenticated loopback-only Electron renderer, forces the hidden PDF surface to compose a white frame, then tracks and cancels the resulting native job through Winspool. Shell file associations and `PrintTo` are not part of the print path.
- Windows passes the selected page dimensions to Electron instead of unconditionally replacing them with the physical printer's default size. This prevents a client-selected A4, Letter, photo, receipt, or label page from being silently resized during the second-stage host render.
- Automatic discovery combines mDNS, administratively scoped UDP multicast, and a bounded scan of the default-route private IPv4 `/24`. Secondary eligible adapters still use mDNS and UDP; **Add computer by IP** remains available for multi-homed systems or when an access point suppresses multicast or client isolation blocks peer discovery. The manual path accepts only private or IPv4 link-local literal IP addresses on the fixed production TLS port `53843` and does not bypass pairing. If that listener cannot bind, RelayPrint stays available as a client without advertising itself as a host.
- Discovery re-evaluates eligible interfaces before announcements and subnet scans. A DHCP address change, Wi-Fi switch, or resume rebuilds multicast membership, restarts mDNS, and replaces the bounded scan plan without changing pairing or pinned peer identity.
- Packaged builds keep the loopback IPP bridge on stable port `53845` so OS queues survive restarts. Development builds request an ephemeral loopback port to avoid colliding with an installed copy; the actual port is written into development-only queues after pairing or catalog refresh.
- Interface scale is stored per installation. Electron applies native page zoom at 100%, 112%, or 125%, while operating-system display scale remains unchanged.
- Windows disables Chromium hardware acceleration for the main desktop surface. RelayPrint waits for both Electron's window readiness and an explicit React renderer handshake, reloads once after a bounded timeout, and records renderer/GPU process failures for black-window diagnosis.
- When at least one local printer is shared, the desktop process prevents idle application/system suspension while still allowing the display and screen saver to turn off. Forced sleep and lid-close sleep still pause LAN service; resume and screen unlock trigger a network check and fresh discovery cycle.
- Installed builds register a per-user login item by default. Windows launches with `--background` into the notification-area tray; macOS detects `wasOpenedAtLogin` and keeps its first window hidden. The in-app setting owns this preference, while macOS may still require explicit approval in the operating system's Login Items settings. Development builds do not register a login item.
