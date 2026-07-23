import { describe, expect, it } from "vitest";
import type { Job } from "./types";
import { filterQueueJobs, newestUnseenFailedJob, queueEmptyState, shouldShowOtherLocalPrinters } from "./view-model";

const job = (id: string, status: Job["status"], ownerDeviceId: string, printerId: string): Job => ({
  id,
  printerId,
  printerName: printerId,
  ownerDeviceId,
  ownerName: ownerDeviceId,
  documentName: id,
  status,
  position: 1,
  pages: 1,
  copies: 1,
  submittedAt: "2026-07-16T00:00:00.000Z",
  updatedAt: "2026-07-16T00:00:00.000Z",
});

describe("queue view model", () => {
  const jobs = [
    job("active", "printing", "self", "printer-a"),
    job("mine", "completed", "self", "printer-b"),
    job("other", "completed", "other", "printer-c"),
  ];

  it("filters queue data for the selected tab", () => {
    expect(filterQueueJobs(jobs, "active", "self").map((item) => item.id)).toEqual(["active"]);
    expect(filterQueueJobs(jobs, "mine", "self").map((item) => item.id)).toEqual(["active", "mine"]);
    expect(filterQueueJobs(jobs, "all", "self")).toEqual(jobs);
  });

  it("uses an empty state that matches each tab", () => {
    expect(queueEmptyState("active").title).toBe("Nothing is printing");
    expect(queueEmptyState("mine").title).toBe("No jobs sent by you");
    expect(queueEmptyState("all").title).toBe("No print history");
  });

  it("selects only the newest failed job that has not been reported", () => {
    const older = { ...job("older", "failed", "self", "printer-a"), updatedAt: "2026-07-16T00:00:01.000Z" };
    const newer = { ...job("newer", "failed", "self", "printer-a"), updatedAt: "2026-07-16T00:00:02.000Z" };
    expect(newestUnseenFailedJob([older, newer, jobs[0]], new Set(["older"]))).toEqual(newer);
    expect(newestUnseenFailedJob([older], new Set(["older"]))).toBeNull();
  });
});

describe("printer list view model", () => {
  it("keeps unshared local printers collapsed when another local printer is shared", () => {
    expect(shouldShowOtherLocalPrinters("", 1, false)).toBe(false);
  });

  it("reveals unshared local printers when setup, search, or manual expansion needs them", () => {
    expect(shouldShowOtherLocalPrinters("", 0, null)).toBe(true);
    expect(shouldShowOtherLocalPrinters("zebra", 1, false)).toBe(true);
    expect(shouldShowOtherLocalPrinters("", 1, true)).toBe(true);
  });

  it("respects an explicit collapse after the automatic first-use expansion", () => {
    expect(shouldShowOtherLocalPrinters("", 0, false)).toBe(false);
  });
});
