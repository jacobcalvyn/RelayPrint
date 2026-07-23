# Diagnostic logging

RelayPrint writes persistent diagnostics from both application processes:

- `desktop.log` records Electron startup, renderer/GPU lifecycle, sidecar readiness, the Windows PDF bridge, the macOS application-process Local Network probe, and control-request failures.
- `agent.log` records printer refreshes, LAN discovery, pairing outcomes, access changes, device forgetting, state-changing IPP operations, sanitized IPP proxy failure stages, native spooler transitions, cancellation routing, and print-job outcomes. Successful repetitive IPP polling is omitted.

Print diagnostics include `print_bridge_started`, `print_render_started`, `print_render_completed`, `print_render_failed`, `print_submission_started`, `native_job_detected`, `native_job_status`, `native_job_status_failed`, `job_cancel_requested`, `remote_cancel_forwarded`, `remote_cancel_response`, `native_cancel_completed`, `native_cancel_failed`, and terminal job events. Tokens, authorization headers, document contents, and spool paths are never logged.

Desktop lifecycle diagnosis includes `tray_ready`, `window_hidden_to_tray`, `window_shown`, `window_started_hidden`, `startup_preference_initialized`, `startup_preference_changed`, `startup_preference_initialization_failed`, `background_hosting_started`, `background_hosting_stopped`, `system_suspending`, `system_resumed`, `screen_locked`, `screen_unlocked`, `network_recovery_completed`, and `network_recovery_failed`. Renderer failures include `renderer_error`, `renderer_ready_timeout`, `renderer_process_gone`, `renderer_load_failed`, and `renderer_console`; a React error is shown as a recoverable reload screen instead of an empty window.

Network diagnosis includes `local_network_permission_probe`, `agent_network_scope`, `lan_listener_bound`, `lan_listener_failed`, `lan_listener_unavailable`, `lan_listener_disabled`, `stale_devices_pruned`, `network_check`, `discovery_method_started`, `discovery_method_failed`, `discovery_unavailable`, `discovery_network_changed`, `discovery_multicast_joined`, `discovery_multicast_join_failed`, `discovery_multicast_leave_failed`, `discovery_announcement_sent`, `discovery_announcement_failed`, `discovery_scan_interfaces`, `discovery_scan_started`, `discovery_scan_completed`, `discovery_scan_failure_examples`, `discovery_scan_requested`, `device_discovered`, `manual_device_discovered`, `manual_device_probe_failed`, and `device_forgotten`. Discovery events include a `method` field such as `mdns`, `udp-multicast`, or `subnet-scan`. Announcement records are emitted on health transitions and at most once every five minutes for an unchanged state; the `suppressed` field reports omitted repetitions. The startup events make it explicit whether an agent is LAN-visible, client-only because the fixed port is unavailable, or loopback-only, and how many expired discovery-only records were removed. The check records host/client access separately, distinguishes inbound from outbound peer evidence, expires evidence after three minutes, records private interface addresses, the active LAN port, discovery state, effective Windows firewall/profile readiness, the owning Windows listener state, and the active Windows network profile when available. Subnet summaries distinguish timeouts, refused connections, unreachable hosts, HTTPS status failures, certificate or identity failures, and invalid identities without logging response bodies. It never records pairing codes or request bodies.

Each log rotates at 5 MiB and keeps three backups (`.1`, `.2`, and `.3`). A complete diagnostic bundle is therefore bounded to approximately 40 MiB across both processes.

## Log locations

- Windows: `%APPDATA%\RelayPrint\logs`
- macOS: `~/Library/Application Support/RelayPrint/logs`

The elevated Windows installer separately writes firewall setup and removal results to `%ProgramData%\RelayPrint\logs\installer.log`. This file remains available when application startup or LAN hosting is blocked.

The same folder can be opened from **Settings → Diagnostics → Open logs folder**.

## Collecting logs from a Windows test computer

1. Start RelayPrint and reproduce the problem once.
2. Record the approximate local time and the action that failed.
3. Open **Settings → Diagnostics → Open logs folder**.
4. Quit RelayPrint so the latest writes are flushed.
5. Zip `desktop.log`, `agent.log`, and any numbered backups, then send the archive with the reproduction notes.

If the application cannot open, paste `%APPDATA%\RelayPrint\logs` into the Windows Explorer address bar. For installation or firewall failures, also collect `%ProgramData%\RelayPrint\logs\installer.log`.

## Privacy and redaction

RelayPrint does not log local control bearer tokens, pairing codes, per-printer capability tokens, authorization headers, request bodies, document names, document contents, or spool-file paths. The host-facing IPP path is sanitized so its capability segment is replaced with `[redacted]`; the OS-facing loopback queue path contains no capability token.

Logs do include operational identifiers such as device, printer, and job IDs, LAN addresses, process IDs, OS/architecture, status codes, and error messages. Treat a log bundle as private diagnostic data and do not post it publicly.
