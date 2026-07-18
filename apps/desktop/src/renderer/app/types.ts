import type { AgentRequest } from "../types";

export type ViewID = "printers" | "computers" | "queue" | "devices" | "settings";
export type UIScale = 1 | 1.12 | 1.25;
export type ActionRunner = (request: AgentRequest, message: string) => Promise<void>;

export const uiScaleOptions: Array<{ value: UIScale; label: string }> = [
  { value: 1, label: "Standard" },
  { value: 1.12, label: "Large" },
  { value: 1.25, label: "Extra large" },
];
