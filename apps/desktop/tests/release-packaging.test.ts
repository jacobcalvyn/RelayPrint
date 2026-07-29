import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { describe, expect, it } from "vitest";

const root = resolve(import.meta.dirname, "../../..");
const rootManifest = JSON.parse(readFileSync(resolve(root, "package.json"), "utf8"));
const desktop = JSON.parse(readFileSync(resolve(root, "apps/desktop/package.json"), "utf8"));
const lockfile = JSON.parse(readFileSync(resolve(root, "package-lock.json"), "utf8"));
const releaseWorkflow = readFileSync(resolve(root, ".github/workflows/release.yml"), "utf8");
const verifyRelease = readFileSync(resolve(root, "scripts/verify-release.mjs"), "utf8");
const releaseNotes = readFileSync(resolve(root, "scripts/generate-release-notes.mjs"), "utf8");
const releaseConfig = readFileSync(resolve(root, ".github/release.yml"), "utf8");

describe("release packaging", () => {
  it("uses one synchronized prerelease version across the release unit", () => {
    expect(rootManifest.version).toMatch(/^\d+\.\d+\.\d+-alpha\.\d+$/);
    expect(desktop.version).toBe(rootManifest.version);
    expect(lockfile.version).toBe(rootManifest.version);
    expect(lockfile.packages[""].version).toBe(rootManifest.version);
    expect(lockfile.packages["apps/desktop"].version).toBe(rootManifest.version);
  });

  it("bundles the project legal documents", () => {
    expect(desktop.build.extraResources).toEqual(
      expect.arrayContaining([
        { from: "../../LICENSE", to: "legal/LICENSE.txt" },
        { from: "../../NOTICE", to: "legal/NOTICE.txt" },
        { from: "../../THIRD_PARTY_NOTICES.txt", to: "legal/THIRD_PARTY_NOTICES.txt" },
        { from: "../../PRIVACY.md", to: "legal/PRIVACY.md" },
      ]),
    );
    expect(desktop.build.nsis.license).toBe("../../LICENSE");
  });

  it("uses versioned platform and architecture artifact names", () => {
    expect(desktop.build.mac.artifactName).toBe("RelayPrint-${version}-macos-${arch}.${ext}");
    expect(desktop.build.win.artifactName).toBe("RelayPrint-${version}-windows-${arch}.${ext}");
  });

  it("requires packaged agents to report clean matching build metadata", () => {
    expect(verifyRelease).toContain('spawnSync(path, ["--version"]');
    expect(verifyRelease).toContain("build.version !== desktopManifest.version");
    expect(verifyRelease).toContain('build.commit.endsWith("-dirty")');
  });

  it("enables hardened macOS signing and notarization", () => {
    expect(desktop.build.mac.hardenedRuntime).toBe(true);
    expect(desktop.build.mac.notarize).toBe(true);
    expect(desktop.build.mac.entitlements).toBe("build/entitlements.mac.plist");
    expect(desktop.scripts["dist:local:mac"]).toContain("--config.mac.identity=-");
    expect(desktop.scripts["dist:local:mac"]).toContain("--config.mac.notarize=false");
    expect(releaseWorkflow).toContain('grep "Identifier=com.relayprint.desktop"');
  });

  it("fails release verification without explicit artifacts", () => {
    const result = spawnSync(process.execPath, [resolve(root, "scripts/verify-release.mjs")], {
      cwd: root,
      encoding: "utf8",
    });
    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain("At least one unpacked directory or release artifact is required");
  });

  it("rejects a correctly named file that is not a real archive", () => {
    const directory = mkdtempSync(join(tmpdir(), "relayprint-release-test-"));
    const artifact = join(directory, `RelayPrint-${desktop.version}-macos-arm64.zip`);
    writeFileSync(artifact, Buffer.alloc(2048, 0x41));
    const result = spawnSync(process.execPath, [resolve(root, "scripts/verify-release.mjs"), artifact], {
      cwd: root,
      encoding: "utf8",
    });
    expect(result.status).not.toBe(0);
    expect(result.stderr).toContain("is not a valid ZIP archive");
  });

  it("keeps release credentials and artifacts behind isolated jobs", () => {
    expect(releaseWorkflow).toContain("environment: release-signing");
    expect(releaseWorkflow).toContain("environment: release-publish");
    expect(releaseWorkflow).toContain("persist-credentials: false");
    expect(releaseWorkflow).toContain("git merge-base --is-ancestor");
    const publishJob = releaseWorkflow.slice(releaseWorkflow.indexOf("  publish:"));
    expect(publishJob).not.toContain("npm ci");
    expect(publishJob.indexOf("Verify build-job digests")).toBeLessThan(publishJob.indexOf("Attest release set"));
    for (const [job, nextJob] of [["macos", "windows"], ["windows", "publish"]]) {
      const start = releaseWorkflow.indexOf(`  ${job}:`);
      const end = releaseWorkflow.indexOf(`\n  ${nextJob}:`, start + 3);
      const body = releaseWorkflow.slice(start, end);
      expect(body.indexOf("Install dependencies and verify source")).toBeLessThan(body.indexOf("Require "));
    }
  });

  it("publishes version-specific notes with categorized pull requests", () => {
    expect(releaseNotes).toContain("CHANGELOG.md has no release section");
    expect(releaseNotes).toContain('"Compatibility", "Qualification", "Known limitations"');
    expect(releaseConfig).toContain("breaking-change");
    expect(releaseConfig).toContain("platform:windows");
    expect(releaseWorkflow).toContain("scripts/generate-release-notes.mjs");
    expect(releaseWorkflow).toContain("--generate-notes");
    expect(releaseWorkflow).toContain("--latest=false");
  });
});
