import type { WebContentsPrintOptions } from "electron";

export type PrintTicket = {
  mediaName?: string;
  widthMicrons?: number;
  heightMicrons?: number;
  orientation?: number;
  sides?: string;
  colorMode?: string;
  quality?: number;
  resolutionDpi?: number;
};

export type WindowsPrintPayload = {
  printerName: string;
  copies: number;
  ticket: PrintTicket;
};

export function buildWindowsPrintOptions(payload: WindowsPrintPayload): WebContentsPrintOptions {
  const ticket = payload.ticket ?? {};
  const hasPageSize = Boolean(ticket.widthMicrons && ticket.heightMicrons);
  const options: WebContentsPrintOptions = {
    silent: true,
    deviceName: payload.printerName,
    printBackground: true,
    copies: payload.copies,
  };
  if (hasPageSize) {
    options.pageSize = { width: ticket.widthMicrons!, height: ticket.heightMicrons! };
  } else {
    options.usePrinterDefaultPageSize = true;
  }
  if (ticket.orientation === 3 || ticket.orientation === 4) {
    options.landscape = ticket.orientation === 4;
  }
  if (ticket.sides) {
    options.duplexMode = ticket.sides === "two-sided-short-edge"
      ? "shortEdge"
      : ticket.sides === "two-sided-long-edge"
        ? "longEdge"
        : "simplex";
  }
  if (ticket.colorMode) {
    options.color = ticket.colorMode !== "monochrome";
  }
  if (ticket.resolutionDpi) {
    options.dpi = { horizontal: ticket.resolutionDpi, vertical: ticket.resolutionDpi };
  }
  return options;
}

export function normalizePrintTicket(value: unknown): PrintTicket {
  const ticket = value && typeof value === "object" ? value as PrintTicket : {};
  const mediaName = typeof ticket.mediaName === "string" ? ticket.mediaName.trim() : "";
  if (mediaName.length > 128 || (mediaName && !/^[A-Za-z0-9_.-]+$/.test(mediaName))) {
    throw new Error("Print media name is invalid");
  }
  const widthMicrons = integerOrZero(ticket.widthMicrons);
  const heightMicrons = integerOrZero(ticket.heightMicrons);
  if ((widthMicrons === 0) !== (heightMicrons === 0)
    || (widthMicrons !== 0 && (widthMicrons < 10_000 || widthMicrons > 2_000_000 || heightMicrons < 10_000 || heightMicrons > 2_000_000))) {
    throw new Error("Print media dimensions are invalid");
  }
  const orientation = integerOrZero(ticket.orientation);
  if (![0, 3, 4].includes(orientation)) throw new Error("Print orientation is unsupported");
  const sides = typeof ticket.sides === "string" ? ticket.sides : "";
  if (!["", "one-sided", "two-sided-long-edge", "two-sided-short-edge"].includes(sides)) {
    throw new Error("Print sides setting is unsupported");
  }
  const colorMode = typeof ticket.colorMode === "string" ? ticket.colorMode : "";
  if (!["", "color", "monochrome"].includes(colorMode)) throw new Error("Print color setting is unsupported");
  const quality = integerOrZero(ticket.quality);
  if (![0, 3, 4, 5].includes(quality)) throw new Error("Print quality is unsupported");
  const resolutionDpi = integerOrZero(ticket.resolutionDpi);
  if (resolutionDpi !== 0 && (resolutionDpi < 72 || resolutionDpi > 2400)) {
    throw new Error("Print resolution is unsupported");
  }
  return { mediaName, widthMicrons, heightMicrons, orientation, sides, colorMode, quality, resolutionDpi };
}

function integerOrZero(value: number | undefined): number {
  return typeof value === "number" && Number.isInteger(value) ? value : 0;
}
