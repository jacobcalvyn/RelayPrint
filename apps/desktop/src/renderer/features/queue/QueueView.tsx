import { useState } from "react";
import { Clipboard, LoaderCircle, X } from "lucide-react";
import { EmptyState } from "../../components/Entity";
import { formatRelativeTime, statusLabel } from "../../format";
import type { Job, Printer } from "../../types";
import { filterQueueJobs, isActiveJob, queueEmptyState, type QueueFilter } from "../../view-model";

export function QueueView({ jobs, printers, selfId, busy, cancellingJobId, cancelJob }: { jobs: Job[]; printers: Printer[]; selfId: string; busy: boolean; cancellingJobId: string; cancelJob: (job: Job) => Promise<void> }) {
  const [filter, setFilter] = useState<QueueFilter>("active");
  const visible = filterQueueJobs(jobs, filter, selfId);
  const printerCount = new Set(visible.map((job) => job.printerId)).size;
  const empty = queueEmptyState(filter);
  return (
    <div className="content-column">
      <div className="toolbar-line">
        <div className="segmented-control">
          <button className={filter === "active" ? "active" : ""} aria-pressed={filter === "active"} onClick={() => setFilter("active")}>Current</button>
          <button className={filter === "mine" ? "active" : ""} aria-pressed={filter === "mine"} onClick={() => setFilter("mine")}>Sent by me</button>
          <button className={filter === "all" ? "active" : ""} aria-pressed={filter === "all"} onClick={() => setFilter("all")}>History</button>
        </div>
        {visible.length ? <span>{visible.length} job{visible.length === 1 ? "" : "s"} · {printerCount} printer{printerCount === 1 ? "" : "s"}</span> : null}
      </div>
      {visible.length === 0 ? <EmptyState icon={Clipboard} title={empty.title} body={empty.body} compact /> : (
        <div className="jobs-table">
          <div className="jobs-head"><span>Document</span><span>Printer</span><span>Sent by</span><span>Status</span><span>Added</span><span /></div>
          {visible.map((job) => (
            <div className="job-row" key={job.id}>
              <div className="document-cell"><Clipboard size={16} /><span><strong>{job.documentName}</strong><small>{job.position > 1 && isActiveJob(job) ? `${job.position - 1} ahead · ` : ""}{job.pages ? `${job.pages} pages` : isActiveJob(job) ? "Preparing" : "Page count unavailable"} · {job.copies === 1 ? "1 copy" : `${job.copies} copies`}</small>{job.error ? <em>{job.error}</em> : null}</span></div>
              <span>{job.printerName}</span>
              <span>{job.ownerName}</span>
              <span className={`job-status ${cancellingJobId === job.id ? "cancelling" : job.status}`}>{job.status === "printing" || cancellingJobId === job.id ? <LoaderCircle className="spin" size={13} /> : null}{cancellingJobId === job.id ? "Cancelling" : statusLabel(job.status)}</span>
              <span>{formatRelativeTime(job.submittedAt)}</span>
              <button className="icon-button" disabled={busy || cancellingJobId === job.id || !isActiveJob(job)} onClick={() => void cancelJob(job)} aria-label={`Cancel ${job.documentName}`} title={printers.find((printer) => printer.id === job.printerId)?.source === "remote" ? "Cancel this print job" : "Cancel job"}><X size={15} /></button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
