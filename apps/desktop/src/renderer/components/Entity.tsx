import { Clipboard, LoaderCircle, type LucideIcon } from "lucide-react";
import { initials, statusLabel } from "../format";
import type { Job } from "../types";

export function Avatar({ label }: { label: string }) {
  return <div className="avatar" aria-label={label}>{initials(label)}</div>;
}

export function StatusDot({ status }: { status: string }) {
  return <span className={`status-dot ${status}`} role="img" aria-label={statusLabel(status)} title={statusLabel(status)} />;
}

export function EmptyState({ icon: Icon, title, body, compact = false }: { icon: LucideIcon; title: string; body: string; compact?: boolean }) {
  return <div className={compact ? "empty-state compact" : "empty-state"}><Icon size={compact ? 22 : 28} /><h2>{title}</h2><p>{body}</p></div>;
}

export function LoadingState() {
  return <div className="loading-state"><LoaderCircle className="spin" size={22} /><span>Starting RelayPrint…</span></div>;
}

export function CompactJob({ job }: { job: Job }) {
  return (
    <div className="compact-job">
      <Clipboard size={15} />
      <div><strong>{job.documentName}</strong><span>{job.ownerName} · {job.pages || "?"} pages</span></div>
      <span className={`job-status ${job.status}`}>{statusLabel(job.status)}</span>
    </div>
  );
}
