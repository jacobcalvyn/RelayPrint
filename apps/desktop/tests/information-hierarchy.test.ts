import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const app = readFileSync(fileURLToPath(new URL("../src/renderer/App.tsx", import.meta.url)), "utf8");
const styles = readFileSync(fileURLToPath(new URL("../src/renderer/styles.css", import.meta.url)), "utf8");

describe("desktop information hierarchy", () => {
  it("keeps printer origin and installation state in one primary location", () => {
    expect(app).not.toContain('className="remote-origin"');
    expect(app).not.toContain('className="installed-state"');
    expect(app).not.toContain("About this printer");
    expect(app).not.toContain("Nothing is waiting to print.");
    expect(app).toContain("From other computers");
    expect(app).toContain("Printer details");
  });

  it("prioritizes shared local printers without hiding the setup path", () => {
    expect(app).toContain("Shared from this computer");
    expect(app).toContain("Other printers on this computer");
    expect(app).toContain("shouldShowOtherLocalPrinters(query, sharedLocalPrinterCount, otherLocalExpanded)");
    expect(app).toContain("aria-expanded={showOtherLocalPrinters}");
    expect(styles).toContain('.collapsible-section-label[aria-expanded="true"]');
  });

  it("separates computer discovery from incoming printer access", () => {
    expect(app).toContain('label: "Printer access"');
    expect(app).not.toContain("Connected devices");
    expect(app).not.toContain("Who can print");
    expect(app).toContain('title="Allowed"');
    expect(app).toContain('title="Blocked"');
  });

  it("keeps healthy network detail in settings and corrects identity feedback", () => {
    expect(app).toContain('state.network.access !== "available"');
    expect(app).toContain("Owner name updated");
    expect(app).not.toContain("Computer name updated");
    expect(app).not.toContain('className="agent-health"');
    expect(styles).not.toContain(".remote-origin");
    expect(styles).not.toContain(".installed-state");
  });

  it("keeps the pairing code visible as persistent sidebar context", () => {
    expect(app).toContain('<PairingCode pin={state.self.pairingPin}');
    expect(app).not.toContain('view === "computers" || view === "devices" ? <PairingCode');
  });
});
