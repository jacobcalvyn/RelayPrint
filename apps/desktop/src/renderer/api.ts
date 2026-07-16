import type { AgentRequest, AgentState } from "./types";

async function browserRequest(input: AgentRequest): Promise<unknown> {
  if (!import.meta.env.DEV) {
    throw new Error("RelayPrint desktop bridge is unavailable");
  }
  const baseUrl = import.meta.env.VITE_AGENT_URL || "http://127.0.0.1:53842";
  const token = import.meta.env.VITE_AGENT_TOKEN || "relayprint-dev";
  const response = await fetch(new URL(input.path, baseUrl), {
    method: input.method ?? "GET",
    headers: {
      Authorization: `Bearer ${token}`,
      ...(input.body === undefined ? {} : { "Content-Type": "application/json" }),
    },
    body: input.body === undefined ? undefined : JSON.stringify(input.body),
  });
  const payload = (await response.json()) as unknown;
  if (!response.ok) {
    const message = typeof payload === "object" && payload && "error" in payload ? String(payload.error) : `Agent request failed (${response.status})`;
    throw new Error(message);
  }
  return payload;
}

export async function agentRequest(input: AgentRequest): Promise<AgentState> {
  const payload = window.relayPrint
    ? await window.relayPrint.request(input)
    : await browserRequest(input);
  return normalizeAgentState(payload);
}

export function normalizeAgentState(payload: unknown): AgentState {
  if (!payload || typeof payload !== "object") {
    throw new Error("RelayPrint received an invalid response from its background service");
  }
  const state = payload as AgentState;
  if (!state.self || !state.network) {
    throw new Error("RelayPrint received an incomplete response from its background service");
  }
  return {
    ...state,
    printers: arrayOrEmpty(state.printers).map((printer) => ({
      ...printer,
      capabilities: arrayOrEmpty(printer.capabilities),
    })),
    devices: arrayOrEmpty(state.devices).map((device) => ({
      ...device,
      printerIds: arrayOrEmpty(device.printerIds),
    })),
    jobs: arrayOrEmpty(state.jobs),
    network: {
      ...state.network,
      addresses: arrayOrEmpty(state.network.addresses),
    },
  };
}

function arrayOrEmpty<T>(value: T[] | null | undefined): T[] {
  return Array.isArray(value) ? value : [];
}
