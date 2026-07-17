import { describe, expect, it } from "vitest";
import { isAllowedAgentRequest } from "../src/main/agent-request-policy.js";

describe("agent request policy", () => {
  it("allows network checks and forced discovery scans", () => {
    expect(isAllowedAgentRequest({ path: "/v1/network/check", method: "POST" })).toBe(true);
    expect(isAllowedAgentRequest({ path: "/v1/network/discover", method: "POST" })).toBe(true);
  });

  it("allows forgetting one exact device ID", () => {
    expect(isAllowedAgentRequest({ path: "/v1/devices/dev_123/forget", method: "POST" })).toBe(true);
    expect(isAllowedAgentRequest({ path: "/v1/devices/dev_123/forget/extra", method: "POST" })).toBe(false);
  });

  it("allows cancelling a job only when both printer and job IDs are explicit", () => {
    expect(isAllowedAgentRequest({ path: "/v1/printers/printer_123/jobs/job_456/cancel", method: "POST" })).toBe(true);
    expect(isAllowedAgentRequest({ path: "/v1/printers/printer_123/jobs/job_456/cancel/extra", method: "POST" })).toBe(false);
  });

  it("rejects unsupported methods, paths, and lookalikes", () => {
    expect(isAllowedAgentRequest({ path: "/v1/network/discover" })).toBe(false);
    expect(isAllowedAgentRequest({ path: "/v1/network/discover/extra", method: "POST" })).toBe(false);
    expect(isAllowedAgentRequest({ path: "https://example.com", method: "POST" })).toBe(false);
    expect(isAllowedAgentRequest({ path: "/v1/jobs", method: "POST" })).toBe(false);
  });
});
