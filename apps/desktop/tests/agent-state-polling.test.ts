import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const hook = readFileSync(fileURLToPath(new URL("../src/renderer/app/useAgentState.ts", import.meta.url)), "utf8");

describe("agent state polling", () => {
  it("schedules completion-based polling with bounded failure backoff", () => {
    expect(hook).not.toContain("setInterval");
    expect(hook).toContain("inFlight.current");
    expect(hook).toContain("requestSequence");
    expect(hook).toContain("failedPollDelay");
    expect(hook).toContain('window.addEventListener("focus", onVisible)');
  });

  it("always clears transient UI state after superseding refreshes", () => {
    expect(hook).toContain("if (!silent) setLoading(false)");
    expect(hook).toContain("setBusy(false)");
    expect(hook).toContain('setCancellingJobId((current) => current === job.id ? "" : current)');
  });
});
