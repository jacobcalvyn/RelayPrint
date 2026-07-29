import { createServer, type IncomingMessage, type Server, type ServerResponse } from "node:http";
import { randomBytes, timingSafeEqual } from "node:crypto";
import { realpath, stat } from "node:fs/promises";
import { basename, extname, relative, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { BrowserWindow } from "electron";
import type { AppLogger } from "./logger.js";
import { buildWindowsPrintOptions, normalizePrintTicket, type PrintTicket } from "./print-ticket.js";

const maxBodyBytes = 16 * 1024;
const maxDocumentBytes = 100 * 1024 * 1024;
const renderTimeoutMs = 20_000;
const renderPreparationTimeoutMs = 10_000;

type PrintRequest = {
  printerName: string;
  filePath: string;
  copies: number;
  ticket: PrintTicket;
};

export class WindowsPrintBridge {
  private server: Server | null = null;
  private token = "";
  private url = "";
  private queue: Promise<void> = Promise.resolve();

  constructor(
    private readonly logger: AppLogger,
    private readonly spoolDir: string,
  ) {}

  async start(): Promise<void> {
    if (process.platform !== "win32" || this.server) return;
    this.token = randomBytes(32).toString("hex");
    this.server = createServer((request, response) => void this.handle(request, response));
    await new Promise<void>((resolveStart, reject) => {
      this.server?.once("error", reject);
      this.server?.listen(0, "127.0.0.1", () => resolveStart());
    });
    const address = this.server.address();
    if (!address || typeof address === "string") {
      throw new Error("Windows print bridge did not bind a loopback port");
    }
    this.url = `http://127.0.0.1:${address.port}`;
    this.server.unref();
    this.logger.info("print_bridge_started", { port: address.port });
  }

  environment(): NodeJS.ProcessEnv {
    if (!this.url || !this.token) return {};
    return {
      RELAYPRINT_WINDOWS_PRINT_BRIDGE_URL: this.url,
      RELAYPRINT_WINDOWS_PRINT_BRIDGE_TOKEN: this.token,
    };
  }

  stop(): void {
    const server = this.server;
    this.server = null;
    this.url = "";
    this.token = "";
    if (server) {
      server.close();
      this.logger.info("print_bridge_stopped");
    }
  }

  private async handle(request: IncomingMessage, response: ServerResponse): Promise<void> {
    response.setHeader("Content-Type", "application/json");
    response.setHeader("Cache-Control", "no-store");
    if (request.method !== "POST" || request.url !== "/print") {
      this.write(response, 404, { ok: false, error: "Print bridge endpoint not found" });
      return;
    }
    if (!this.authorized(request.headers.authorization)) {
      this.logger.warn("print_bridge_request_rejected", { reason: "invalid_token" });
      this.write(response, 401, { ok: false, error: "Invalid print bridge token" });
      return;
    }

    let payload: PrintRequest;
    try {
      payload = JSON.parse(await readBody(request)) as PrintRequest;
      await this.validate(payload);
    } catch (error) {
      this.logger.warn("print_bridge_request_rejected", { reason: errorMessage(error) });
      this.write(response, 400, { ok: false, error: errorMessage(error) });
      return;
    }

    try {
      await this.enqueue(() => this.print(payload));
      this.write(response, 200, { ok: true });
    } catch (error) {
      this.logger.error("print_render_failed", {
        printerName: payload.printerName,
        documentId: basename(payload.filePath),
        error: errorMessage(error),
      });
      this.write(response, 502, { ok: false, error: errorMessage(error) });
    }
  }

  private authorized(header: string | undefined): boolean {
    const provided = Buffer.from((header ?? "").replace(/^Bearer\s+/i, ""), "utf8");
    const expected = Buffer.from(this.token, "utf8");
    return provided.length === expected.length && timingSafeEqual(provided, expected);
  }

  private async validate(payload: PrintRequest): Promise<void> {
    if (!payload || typeof payload.printerName !== "string" || !payload.printerName.trim()) {
      throw new Error("Printer name is required");
    }
    if (typeof payload.filePath !== "string" || !payload.filePath.trim()) {
      throw new Error("Print file is required");
    }
    if (payload.copies !== 1) {
      throw new Error("Windows printing currently supports one copy per job");
    }
    if (extname(payload.filePath).toLowerCase() !== ".pdf") {
      throw new Error("Windows print bridge accepts PDF documents only");
    }
    payload.ticket = normalizePrintTicket(payload.ticket);
    const [spoolRoot, filePath] = await Promise.all([realpath(this.spoolDir), realpath(payload.filePath)]);
    const pathFromRoot = relative(spoolRoot, filePath);
    if (!pathFromRoot || pathFromRoot.startsWith("..") || resolve(spoolRoot, pathFromRoot) !== filePath) {
      throw new Error("Print file is outside the RelayPrint spool directory");
    }
    const info = await stat(filePath);
    if (!info.isFile() || info.size < 1 || info.size > maxDocumentBytes) {
      throw new Error("Print file is not a valid RelayPrint document");
    }
    payload.filePath = filePath;
    payload.printerName = payload.printerName.trim();
  }

  private enqueue(operation: () => Promise<void>): Promise<void> {
    const result = this.queue.then(operation, operation);
    this.queue = result.catch(() => undefined);
    return result;
  }

  private async print(payload: PrintRequest): Promise<void> {
    const printWindow = new BrowserWindow({
      width: 800,
      height: 900,
      show: false,
      paintWhenInitiallyHidden: true,
      backgroundColor: "#ffffff",
      webPreferences: {
        backgroundThrottling: false,
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true,
        plugins: true,
      },
    });
    printWindow.webContents.setWindowOpenHandler(() => ({ action: "deny" }));
    try {
      const printers = await printWindow.webContents.getPrintersAsync();
      if (!printers.some((printer) => printer.name === payload.printerName)) {
        throw new Error("Selected Windows printer is no longer installed");
      }
      this.logger.info("print_render_started", {
        printerName: payload.printerName,
        documentId: basename(payload.filePath),
        copies: payload.copies,
      });
      await printWindow.loadURL(pathToFileURL(payload.filePath).toString());
      await preparePDFForPrint(printWindow);
      this.logger.info("print_render_ready", {
        printerName: payload.printerName,
        documentId: basename(payload.filePath),
      });
      await new Promise<void>((resolvePrint, rejectPrint) => {
        const timeout = setTimeout(() => rejectPrint(new Error("Windows PDF rendering timed out")), renderTimeoutMs);
        printWindow.webContents.print(buildWindowsPrintOptions(payload), (success, failureReason) => {
          clearTimeout(timeout);
          if (!success) {
            rejectPrint(new Error(failureReason || "Windows rejected the rendered PDF"));
            return;
          }
          resolvePrint();
        });
      });
      this.logger.info("print_render_completed", {
        printerName: payload.printerName,
        documentId: basename(payload.filePath),
      });
    } finally {
      if (!printWindow.isDestroyed()) printWindow.destroy();
    }
  }

  private write(response: ServerResponse, status: number, payload: unknown): void {
    response.writeHead(status);
    response.end(JSON.stringify(payload));
  }
}

async function preparePDFForPrint(printWindow: BrowserWindow): Promise<void> {
  const preparation = (async () => {
    // capturePage temporarily makes hidden contents visible to Chromium's
    // compositor. This prevents printing the PDF viewer before its first frame.
    const firstFrame = await printWindow.webContents.capturePage(undefined, {
      stayHidden: true,
      stayAwake: true,
    });
    if (firstFrame.isEmpty()) {
      throw new Error("Windows PDF renderer did not produce a frame");
    }
    await new Promise((resolveDelay) => setTimeout(resolveDelay, frameLooksUniformlyDark(firstFrame) ? 900 : 350));
    const settledFrame = await printWindow.webContents.capturePage(undefined, {
      stayHidden: true,
      stayAwake: true,
    });
    if (settledFrame.isEmpty()) {
      throw new Error("Windows PDF renderer lost its frame");
    }
    if (frameLooksUniformlyDark(settledFrame)) {
      throw new Error("Windows PDF renderer produced a uniformly dark frame");
    }
  })();
  let timeout: NodeJS.Timeout | undefined;
  try {
    await Promise.race([
      preparation,
      new Promise<never>((_resolve, reject) => {
        timeout = setTimeout(() => reject(new Error("Windows PDF renderer did not become ready")), renderPreparationTimeoutMs);
      }),
    ]);
  } finally {
    if (timeout) clearTimeout(timeout);
  }
}

function frameLooksUniformlyDark(frame: Electron.NativeImage): boolean {
  const { width, height } = frame.getSize();
  const bitmap = frame.toBitmap();
  if (width < 1 || height < 1 || bitmap.length < width * height * 4) return true;
  const step = Math.max(1, Math.floor(Math.sqrt((width * height) / 4_096)));
  let samples = 0;
  let dark = 0;
  for (let y = 0; y < height; y += step) {
    for (let x = 0; x < width; x += step) {
      const offset = (y * width + x) * 4;
      if (Math.max(bitmap[offset], bitmap[offset + 1], bitmap[offset + 2]) < 16) dark += 1;
      samples += 1;
    }
  }
  return samples > 0 && dark / samples >= 0.995;
}

async function readBody(request: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of request) {
    const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    size += buffer.length;
    if (size > maxBodyBytes) throw new Error("Print bridge request is too large");
    chunks.push(buffer);
  }
  return Buffer.concat(chunks).toString("utf8");
}

function errorMessage(value: unknown): string {
  return value instanceof Error ? value.message : String(value);
}
