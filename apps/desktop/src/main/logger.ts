import { appendFileSync, mkdirSync, renameSync, statSync, unlinkSync } from "node:fs";
import { dirname } from "node:path";

export type LogFields = Record<string, string | number | boolean | null | undefined>;

export interface AppLogger {
  info(event: string, fields?: LogFields): void;
  warn(event: string, fields?: LogFields): void;
  error(event: string, fields?: LogFields): void;
}

export class FileLogger implements AppLogger {
  constructor(
    private readonly filePath: string,
    private readonly maxBytes = 5 * 1024 * 1024,
    private readonly backups = 3,
  ) {
    mkdirSync(dirname(filePath), { recursive: true, mode: 0o700 });
  }

  info(event: string, fields: LogFields = {}): void {
    this.write("info", event, fields);
  }

  warn(event: string, fields: LogFields = {}): void {
    this.write("warn", event, fields);
  }

  error(event: string, fields: LogFields = {}): void {
    this.write("error", event, fields);
  }

  private write(level: string, event: string, fields: LogFields): void {
    const record = JSON.stringify({
      timestamp: new Date().toISOString(),
      level,
      component: "desktop",
      event,
      ...cleanFields(fields),
    });
    try {
      this.rotateIfNeeded(Buffer.byteLength(record) + 1);
      appendFileSync(this.filePath, `${record}\n`, { encoding: "utf8", mode: 0o600 });
    } catch (error) {
      console.error(`[RelayPrint logger] ${error instanceof Error ? error.message : String(error)}`);
    }
  }

  private rotateIfNeeded(incomingBytes: number): void {
    let currentBytes = 0;
    try {
      currentBytes = statSync(this.filePath).size;
    } catch {
      return;
    }
    if (currentBytes + incomingBytes <= this.maxBytes) return;

    for (let index = this.backups; index >= 1; index -= 1) {
      const source = index === 1 ? this.filePath : `${this.filePath}.${index - 1}`;
      const destination = `${this.filePath}.${index}`;
      try {
        unlinkSync(destination);
      } catch {
        // The destination does not exist yet.
      }
      try {
        renameSync(source, destination);
      } catch {
        // The source does not exist yet.
      }
    }
  }
}

function cleanFields(fields: LogFields): LogFields {
  const cleaned: LogFields = {};
  for (const [key, value] of Object.entries(fields)) {
    if (value === undefined || isSensitiveKey(key)) continue;
    cleaned[key] = typeof value === "string" ? value.replace(/[\r\n\t]+/g, " ").slice(0, 2_000) : value;
  }
  return cleaned;
}

function isSensitiveKey(key: string): boolean {
  return /token|authorization|pin|password|secret|document|body|file/i.test(key);
}
