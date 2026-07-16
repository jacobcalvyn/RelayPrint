import { describe, expect, it } from "vitest";
import { formatRelativeTime, initials, statusLabel, userFacingError } from "./format";

describe("format helpers", () => {
  it("formats recent timestamps", () => {
    expect(formatRelativeTime("2026-07-14T00:00:00Z", Date.parse("2026-07-14T00:00:45Z"))).toBe("45s ago");
  });

  it("creates compact owner initials", () => {
    expect(initials("Alex Morgan")).toBe("AM");
    expect(initials("Finance")).toBe("F");
  });

  it("normalizes status labels", () => {
    expect(statusLabel("printing")).toBe("Printing");
    expect(statusLabel("queued")).toBe("Waiting");
    expect(statusLabel("completed")).toBe("Printed");
    expect(statusLabel("allowed")).toBe("Connected");
    expect(statusLabel("cancel_failed")).toBe("Cancel Failed");
  });

  it("hides transport details from user-facing errors", () => {
    const fallback = "RelayPrint is not responding.";
    expect(userFacingError(new Error("Error invoking remote method 'agent:request': Error: fetch failed ECONNREFUSED 127.0.0.1"), fallback)).toBe(fallback);
    expect(userFacingError(new Error("Error invoking remote method 'agent:request': Error: print job not found"), fallback)).toBe("This print job is no longer available.");
    expect(userFacingError(new Error("Printer host is unavailable"), fallback)).toBe("Printer host is unavailable");
  });
});
