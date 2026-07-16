import { contextBridge, ipcRenderer } from "electron";
import type { AgentRequest } from "./agent-client.js";

contextBridge.exposeInMainWorld("relayPrint", {
  platform: process.platform,
  request: (input: AgentRequest) => ipcRenderer.invoke("agent:request", input),
  openLogs: () => ipcRenderer.invoke("app:open-logs"),
  getStartupSettings: () => ipcRenderer.invoke("app:get-startup-settings"),
  setStartupSettings: (enabled: boolean) => ipcRenderer.invoke("app:set-startup-settings", enabled),
  setZoomFactor: (factor: number) => ipcRenderer.invoke("app:set-zoom-factor", factor),
  resetLocalNetworkPermission: () => ipcRenderer.invoke("app:reset-local-network-permission"),
  rendererReady: () => ipcRenderer.send("app:renderer-ready"),
  reportRendererError: (report: { message: string; stack?: string; componentStack?: string }) => ipcRenderer.send("app:renderer-error", report),
});
