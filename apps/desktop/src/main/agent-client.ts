import { spawn, type ChildProcess } from "node:child_process";
import { createSocket } from "node:dgram";
import { createInterface } from "node:readline";
import { join } from "node:path";
import { app } from "electron";
import type { AppLogger } from "./logger.js";
import { isAllowedAgentRequest, type AgentRequest } from "./agent-request-policy.js";

export type { AgentRequest } from "./agent-request-policy.js";

type ReadyRecord = {
  type: "ready";
  localUrl: string;
  token: string;
  deviceId: string;
  lanPort: number;
  ippProxyPort: number;
  pid: number;
  version: string;
  commit: string;
  protocolVersion: number;
};

export type AgentRuntimeStatus = "starting" | "online" | "offline" | "stopped";

export class AgentClient {
  private child: ChildProcess | null = null;
  private ready: ReadyRecord | null = null;
  private readyPromise: Promise<ReadyRecord> | null = null;
  private stopping = false;
  private stderrTail: string[] = [];
  private restartTimer: NodeJS.Timeout | null = null;
  private stableTimer: NodeJS.Timeout | null = null;
  private restartAttempts = 0;

  constructor(
    private readonly logger: AppLogger,
    private readonly logDir: string,
    private readonly extraEnvironment: () => NodeJS.ProcessEnv = () => ({}),
    private readonly onStatusChange: (status: AgentRuntimeStatus) => void = () => {},
  ) {}

  start(): Promise<ReadyRecord> {
    if (this.ready) return Promise.resolve(this.ready);
    if (this.readyPromise) return this.readyPromise;
    if (this.restartTimer) {
      clearTimeout(this.restartTimer);
      this.restartTimer = null;
    }

    this.readyPromise = new Promise<ReadyRecord>((resolve, reject) => {
      this.stopping = false;
      this.stderrTail = [];
      this.onStatusChange("starting");
      this.requestDarwinLocalNetworkPermission();
      const executable = process.platform === "win32" ? "relayprint-agent.exe" : "relayprint-agent";
      const agentPath = app.isPackaged
        ? join(process.resourcesPath, "bin", executable)
        : join(app.getAppPath(), "resources", "bin", executable);
      const dataPath = join(app.getPath("userData"), "agent");
      this.logger.info("agent_spawn", { agentPath, platform: process.platform, arch: process.arch });
      const args = ["--data-dir", dataPath, "--log-dir", this.logDir];
      if (!app.isPackaged) {
        args.push("--ipp-proxy-port=0");
      }
      if (app.isPackaged && process.platform === "darwin") {
        args.push("--local-network-permission-declared=true");
      }
      const child = spawn(agentPath, args, {
        stdio: ["ignore", "pipe", "pipe"],
        windowsHide: true,
        env: { ...process.env, ...this.extraEnvironment() },
      });
      this.child = child;

      const timeout = setTimeout(() => {
        this.logger.error("agent_ready_timeout", { timeoutMs: 15_000 });
        reject(new Error("RelayPrint agent did not become ready within 15 seconds"));
        child.kill();
      }, 15_000);

      const lines = createInterface({ input: child.stdout });
      lines.on("line", (line) => {
        try {
          const record = JSON.parse(line) as Partial<ReadyRecord>;
          if (record.type === "ready" && record.localUrl && record.token) {
            clearTimeout(timeout);
            this.ready = record as ReadyRecord;
            this.logger.info("agent_ready", {
              pid: this.ready.pid,
              deviceId: this.ready.deviceId,
              lanPort: this.ready.lanPort,
              version: this.ready.version,
              commit: this.ready.commit,
              protocolVersion: this.ready.protocolVersion,
            });
            this.onStatusChange("online");
            if (this.stableTimer) clearTimeout(this.stableTimer);
            this.stableTimer = setTimeout(() => {
              this.restartAttempts = 0;
              this.stableTimer = null;
            }, 30_000);
            this.stableTimer.unref();
            resolve(this.ready);
          }
        } catch {
          // Agent stdout is a machine-readable channel. Ignore non-JSON diagnostics.
        }
      });

      child.stderr.on("data", (chunk: Buffer) => {
        const message = chunk.toString().trimEnd();
        console.error(`[agent] ${message}`);
        this.stderrTail.push(...message.split(/\r?\n/).filter(Boolean));
        this.stderrTail = this.stderrTail.slice(-20);
      });
      child.once("error", (error) => {
        clearTimeout(timeout);
        this.logger.error("agent_process_error", { error: error.message });
        this.onStatusChange("offline");
        reject(error);
      });
      child.once("exit", (code, signal) => {
        clearTimeout(timeout);
        const wasReady = this.ready !== null;
        const wasStopping = this.stopping;
        const expected = wasStopping;
        if (expected) {
          this.logger.info("agent_exit", { code, signal });
        } else {
          this.logger.error("agent_exit", { code, signal, stderrTail: this.stderrTail.join(" | ") });
        }
        if (this.child === child) {
          this.child = null;
          this.ready = null;
          this.readyPromise = null;
        }
        this.onStatusChange(wasStopping ? "stopped" : "offline");
        this.stopping = false;
        if (!wasStopping) this.scheduleRestart(`exit:${code ?? signal ?? "unknown"}`);
        if (!wasReady) {
          reject(new Error(`RelayPrint agent exited before readiness (${code ?? signal ?? "unknown"})`));
        }
      });
    });

    return this.readyPromise;
  }

  private scheduleRestart(reason: string): void {
    if (this.stopping || this.restartTimer) return;
    const attempt = this.restartAttempts + 1;
    this.restartAttempts = attempt;
    const delayMs = Math.min(1_000 * 2 ** Math.min(attempt - 1, 5), 30_000);
    this.logger.warn("agent_restart_scheduled", { reason, attempt, delayMs });
    this.restartTimer = setTimeout(() => {
      this.restartTimer = null;
      this.logger.info("agent_restart_attempt", { attempt });
      void this.start().catch((error) => {
        this.logger.error("agent_restart_failed", { attempt, error: error instanceof Error ? error.message : String(error) });
      });
    }, delayMs);
    this.restartTimer.unref();
  }

  private requestDarwinLocalNetworkPermission(): void {
    if (process.platform !== "darwin" || !app.isPackaged) return;

    const socket = createSocket({ type: "udp4", reuseAddr: true });
    let finished = false;
    let timer: NodeJS.Timeout | undefined;
    const finish = (event: "sent" | "failed" | "timeout", error?: Error | null) => {
      if (finished) return;
      finished = true;
      if (timer) clearTimeout(timer);
      if (event === "sent") {
        this.logger.info("local_network_permission_probe", { result: event });
      } else {
        this.logger.warn("local_network_permission_probe", { result: event, error: error?.message });
      }
      try {
        socket.close();
      } catch {
        // The socket may fail before bind completes.
      }
    };

    socket.once("error", (error) => finish("failed", error));
    socket.bind(0, "0.0.0.0", () => {
      socket.unref();
      try {
        socket.setMulticastTTL(1);
        const payload = Buffer.from('{"type":"permission-probe"}', "utf8");
        socket.send(payload, 53844, "239.255.77.78", (error) => finish(error ? "failed" : "sent", error));
      } catch (error) {
        finish("failed", error instanceof Error ? error : new Error(String(error)));
      }
    });
    timer = setTimeout(() => finish("timeout"), 2_000);
  }

  async request(input: AgentRequest): Promise<unknown> {
    const method = input.method ?? "GET";
    if (!isAllowedAgentRequest(input)) {
      this.logger.warn("agent_request_rejected", { method, path: input.path });
      throw new Error("Rejected unsupported agent request");
    }
    const ready = await this.start();
    const response = await fetch(new URL(input.path, ready.localUrl), {
      method,
      headers: {
        Authorization: `Bearer ${ready.token}`,
        ...(input.body === undefined ? {} : { "Content-Type": "application/json" }),
      },
      body: input.body === undefined ? undefined : JSON.stringify(input.body),
      signal: AbortSignal.timeout(10_000),
    });
    const payload = (await response.json()) as unknown;
    if (!response.ok) {
      const code = typeof payload === "object" && payload && "code" in payload ? String(payload.code) : "agent_request_failed";
      this.logger.warn("agent_request_failed", { method, path: input.path, status: response.status, code });
      const message = typeof payload === "object" && payload && "message" in payload
        ? String(payload.message)
        : typeof payload === "object" && payload && "error" in payload
          ? String(payload.error)
          : `Agent request failed (${response.status})`;
      throw new Error(message);
    }
    return payload;
  }

  stop(): void {
    if (this.restartTimer) clearTimeout(this.restartTimer);
    if (this.stableTimer) clearTimeout(this.stableTimer);
    this.restartTimer = null;
    this.stableTimer = null;
    const child = this.child;
    this.child = null;
    this.ready = null;
    this.readyPromise = null;
    if (child) {
      this.stopping = true;
      this.onStatusChange("stopped");
      this.logger.info("agent_stop", { pid: child.pid ?? null });
      child.kill("SIGTERM");
    }
  }
}
