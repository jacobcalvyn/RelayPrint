export type DeviceAccess = "discovered" | "allowed" | "blocked";
export type DeviceStatus = "online" | "offline" | "reconnect_required";
export type PrinterStatus = "ready" | "busy" | "paused" | "offline";
export type JobStatus = "held" | "queued" | "printing" | "stopped" | "cancelling" | "completed" | "failed" | "cancelled" | "unknown";
export type NetworkAccessStatus = "checking" | "available" | "needs_attention";

export type BuildInfo = {
  version: string;
  commit: string;
  protocolVersion: number;
  os: string;
  arch: string;
};

export type DesktopBuildInfo = {
  version: string;
  platform: "darwin" | "win32" | "linux";
  arch: string;
  packaged: boolean;
};

export type SelfDevice = {
  id: string;
  ownerName: string;
  hostname: string;
  fingerprint: string;
  pairingPin: string;
};

export type Device = {
  id: string;
  ownerName: string;
  hostname: string;
  ip: string;
  address: string;
  fingerprint: string;
  status: DeviceStatus;
  access: DeviceAccess;
  printerIds: string[];
  lastSeen: string;
};

export type Printer = {
  id: string;
  systemName: string;
  displayName: string;
  hostDeviceId: string;
  hostName: string;
  ownerName: string;
  address: string;
  canInstall: boolean;
  source: "local" | "remote";
  status: PrinterStatus;
  shared: boolean;
  capabilities: string[];
  updatedAt: string;
};

export type Job = {
  id: string;
  printerId: string;
  printerName: string;
  ownerDeviceId: string;
  ownerName: string;
  documentName: string;
  status: JobStatus;
  position: number;
  pages: number;
  copies: number;
  submittedAt: string;
  updatedAt: string;
  error?: string;
};

export type NetworkStatus = {
  access: NetworkAccessStatus;
  hostAccess: "checking" | "configured" | "available" | "blocked" | "unknown";
  clientAccess: "checking" | "available" | "degraded" | "unavailable";
  permission: "checking" | "available" | "needs_attention" | "missing" | "unknown";
  discovery: "starting" | "active" | "restarting" | "unavailable";
  listener: "checking" | "bound" | "missing" | "unknown";
  firewall: "allowed" | "profile_mismatch" | "missing" | "unknown" | "not_applicable";
  networkProfile: string;
  message: string;
  serviceType: string;
  lanPort: number;
  addresses: string[];
  lastCheckedAt: string;
  lastPeerSeenAt?: string;
  settingsAction: boolean;
  permissionBasis: string;
};

export type AgentState = {
  self: SelfDevice;
  build: BuildInfo;
  printers: Printer[];
  devices: Device[];
  jobs: Job[];
  network: NetworkStatus;
};

export type AgentRequest = {
  path: string;
  method?: "GET" | "POST";
  body?: unknown;
};

export type StartupSettings = {
  enabled: boolean;
  active: boolean;
  supported: boolean;
  status: "active" | "disabled" | "requires_approval" | "inactive" | "unavailable";
};

declare global {
  interface Window {
    relayPrint?: {
      platform: "darwin" | "win32" | "linux";
      request: (input: AgentRequest) => Promise<unknown>;
      openLogs: () => Promise<boolean>;
      getBuildInfo: () => Promise<DesktopBuildInfo>;
      copyVersionInfo: (agent: BuildInfo) => Promise<boolean>;
      getStartupSettings: () => Promise<StartupSettings>;
      setStartupSettings: (enabled: boolean) => Promise<StartupSettings>;
      repairStartupSettings: () => Promise<StartupSettings>;
      setZoomFactor: (factor: number) => Promise<number>;
      resetLocalNetworkPermission: () => Promise<boolean>;
      rendererReady: () => void;
      reportRendererError: (report: { message: string; stack?: string; componentStack?: string }) => void;
    };
  }
}
