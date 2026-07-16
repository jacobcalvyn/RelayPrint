export function formatRelativeTime(value: string, now = Date.now()): string {
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp)) return "Unknown";
  const seconds = Math.max(0, Math.floor((now - timestamp) / 1000));
  if (seconds < 10) return "Just now";
  if (seconds < 60) return `${seconds}s ago`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.floor(hours / 24);
  return `${days}d ago`;
}

export function initials(value: string): string {
  return value
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("") || "?";
}

export function statusLabel(value: string): string {
  const labels: Record<string, string> = {
    allowed: "Connected",
    discovered: "Not connected",
    ready: "Ready",
    busy: "In use",
    held: "Waiting",
    queued: "Waiting",
    stopped: "Needs attention",
    cancelling: "Cancelling",
    completed: "Printed",
    failed: "Failed",
    cancelled: "Cancelled",
    unknown: "Check host",
  };
  if (labels[value]) return labels[value];
  return value
    .split(/[_-]+/)
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(" ");
}

export function userFacingError(value: unknown, fallback: string): string {
  const original = value instanceof Error ? value.message : String(value ?? "");
  const message = original
    .replace(/^Error invoking remote method ['"]agent:request['"]:\s*(?:Error:\s*)?/i, "")
    .trim();
  if (!message) return fallback;
  if (/unsupported agent request/i.test(message)) return "This action needs the latest RelayPrint version on both computers.";
  if (/job (?:was )?not found|print job not found/i.test(message)) return "This print job is no longer available.";
  if (/job is not active|current status is (?:completed|cancelled)/i.test(message)) return "This print job has already finished.";
  if (/(?:ECONN|EHOST|ENOTFOUND|ETIMEDOUT|fetch failed|desktop bridge|agent|localhost|127\.0\.0\.1|status \d{3})/i.test(message)) return fallback;
  return message.length > 180 ? fallback : message;
}
