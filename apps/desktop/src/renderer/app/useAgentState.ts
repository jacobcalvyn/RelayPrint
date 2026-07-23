import { useCallback, useEffect, useRef, useState } from "react";
import { agentRequest } from "../api";
import { userFacingError } from "../format";
import type { AgentRequest, AgentState, Job } from "../types";
import { newestUnseenFailedJob } from "../view-model";

const normalPollDelay = 4_000;
const failedPollDelay = 12_000;

const emptyState: AgentState = {
  self: { id: "", ownerName: "", hostname: "", fingerprint: "", pairingPin: "------" },
  build: { version: "development", commit: "unknown", protocolVersion: 0, os: "unknown", arch: "unknown" },
  printers: [],
  devices: [],
  jobs: [],
  network: {
    access: "checking",
    hostAccess: "checking",
    clientAccess: "checking",
    permission: "checking",
    discovery: "starting",
    listener: "checking",
    firewall: "unknown",
    networkProfile: "unknown",
    message: "Checking local network access.",
    serviceType: "_relayprint._tcp",
    lanPort: 53843,
    addresses: [],
    lastCheckedAt: "",
    settingsAction: false,
    permissionBasis: "runtime-probe",
  },
};

export function useAgentState() {
  const [state, setState] = useState<AgentState>(emptyState);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [toast, setToast] = useState("");
  const [failedJob, setFailedJob] = useState<Job | null>(null);
  const [cancellingJobId, setCancellingJobId] = useState("");
  const requestSequence = useRef(0);
  const inFlight = useRef<Promise<boolean> | null>(null);
  const stateInitialized = useRef(false);
  const seenFailedJobIds = useRef(new Set<string>());

  const acceptState = useCallback((next: AgentState) => {
    const newlyFailed = newestUnseenFailedJob(next.jobs, seenFailedJobIds.current);
    for (const job of next.jobs) {
      if (job.status === "failed") seenFailedJobIds.current.add(job.id);
    }
    if (stateInitialized.current && newlyFailed) setFailedJob(newlyFailed);
    stateInitialized.current = true;
    setState(next);
  }, []);

  const loadState = useCallback((silent = false, force = false): Promise<boolean> => {
    if (!force && inFlight.current) return inFlight.current;
    if (!silent) setLoading(true);
    const sequence = ++requestSequence.current;
    const pending = agentRequest({ path: "/v1/state" })
      .then((next) => {
        if (sequence === requestSequence.current) {
          acceptState(next);
          setError("");
        }
        return true;
      })
      .catch((requestError: unknown) => {
        if (sequence === requestSequence.current) {
          setError(userFacingError(requestError, "RelayPrint is not responding. Restart the app and try again."));
        }
        return false;
      })
      .finally(() => {
        if (inFlight.current === pending) inFlight.current = null;
        if (!silent) setLoading(false);
      });
    inFlight.current = pending;
    return pending;
  }, [acceptState]);

  useEffect(() => {
    let stopped = false;
    let timer = 0;
    const schedule = (delay: number) => {
      if (stopped) return;
      timer = window.setTimeout(() => {
        void loadState(true).then((ok) => schedule(ok ? normalPollDelay : failedPollDelay));
      }, delay);
    };
    void loadState(false).then((ok) => schedule(ok ? normalPollDelay : failedPollDelay));
    const onVisible = () => {
      if (document.visibilityState === "visible") void loadState(true, true);
    };
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("focus", onVisible);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("focus", onVisible);
    };
  }, [loadState]);

  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(() => setToast(""), 2_400);
    return () => window.clearTimeout(timer);
  }, [toast]);

  const runAction = useCallback(async (request: AgentRequest, successMessage: string) => {
    setBusy(true);
    const sequence = ++requestSequence.current;
    try {
      const next = await agentRequest(request);
      if (sequence === requestSequence.current) {
        acceptState(next);
        setToast(successMessage);
        setError("");
      }
    } catch (requestError) {
      if (sequence === requestSequence.current) {
        setError(userFacingError(requestError, "That action could not be completed. Try again."));
      }
    } finally {
      setBusy(false);
    }
  }, [acceptState]);

  const cancelJob = useCallback(async (job: Job) => {
    setCancellingJobId(job.id);
    const sequence = ++requestSequence.current;
    try {
      await agentRequest({ path: `/v1/printers/${job.printerId}/jobs/${job.id}/cancel`, method: "POST" });
      const next = await agentRequest({ path: "/v1/state" });
      if (sequence === requestSequence.current) {
        acceptState(next);
        setToast("Print job cancelled");
        setError("");
      }
    } catch (requestError) {
      if (sequence === requestSequence.current) {
        setError(userFacingError(requestError, "This print job could not be cancelled. Check the printer host and try again."));
      }
      void loadState(true, true);
    } finally {
      setCancellingJobId((current) => current === job.id ? "" : current);
    }
  }, [acceptState, loadState]);

  const reportError = useCallback((message: string) => setError(message), []);

  return {
    state,
    loading,
    busy,
    error,
    toast,
    failedJob,
    cancellingJobId,
    runAction,
    cancelJob,
    refresh: () => loadState(false, true),
    dismissError: () => setError(""),
    dismissFailedJob: () => setFailedJob(null),
    reportError,
  };
}
