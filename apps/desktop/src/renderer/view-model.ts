import type { Job } from "./types";

export type QueueFilter = "active" | "mine" | "all";

const activeStatuses = new Set(["held", "queued", "printing", "stopped", "cancelling"]);

export function isActiveJob(job: Job): boolean {
  return activeStatuses.has(job.status);
}

export function filterQueueJobs(jobs: Job[], filter: QueueFilter, selfId: string): Job[] {
  if (filter === "all") return jobs;
  if (filter === "mine") return jobs.filter((job) => job.ownerDeviceId === selfId);
  return jobs.filter(isActiveJob);
}

export function queueEmptyState(filter: QueueFilter): { title: string; body: string } {
  if (filter === "mine") return { title: "No jobs sent by you", body: "Print jobs you send will appear here." };
  if (filter === "all") return { title: "No print history", body: "Finished and cancelled jobs will appear here." };
  return { title: "Nothing is printing", body: "New print jobs will appear here." };
}

export function newestUnseenFailedJob(jobs: Job[], seenJobIds: ReadonlySet<string>): Job | null {
  let newest: Job | null = null;
  let newestTimestamp = Number.NEGATIVE_INFINITY;
  for (const job of jobs) {
    if (job.status !== "failed" || seenJobIds.has(job.id)) continue;
    const timestamp = Date.parse(job.updatedAt);
    const comparableTimestamp = Number.isFinite(timestamp) ? timestamp : 0;
    if (!newest || comparableTimestamp > newestTimestamp) {
      newest = job;
      newestTimestamp = comparableTimestamp;
    }
  }
  return newest;
}

export function shouldShowOtherLocalPrinters(query: string, sharedPrinterCount: number, expanded: boolean | null): boolean {
  if (query.trim().length > 0) return true;
  return expanded ?? sharedPrinterCount === 0;
}
