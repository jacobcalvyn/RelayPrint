import { spawnSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join, resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const binDir = join(root, "apps", "desktop", "resources", "bin");
const target = process.argv[2] ?? "host";
const targetConfig = {
  host: { goos: process.platform === "win32" ? "windows" : process.platform, goarch: process.arch === "arm64" ? "arm64" : "amd64" },
  "windows-amd64": { goos: "windows", goarch: "amd64" },
};
const selected = targetConfig[target];
if (!selected) {
  throw new Error(`Unsupported agent target: ${target}`);
}
const executable = selected.goos === "windows" ? "relayprint-agent.exe" : "relayprint-agent";
const goCache = join(root, ".cache", "go-build");
const goModCache = join(root, ".cache", "go-mod");
const clangCache = join(root, ".cache", "clang");

mkdirSync(binDir, { recursive: true });
mkdirSync(goCache, { recursive: true });
mkdirSync(goModCache, { recursive: true });
mkdirSync(clangCache, { recursive: true });

const goArgs = ["build", "-trimpath"];
if (selected.goos === "darwin") {
  goArgs.push("-ldflags=-linkmode=external");
}
goArgs.push("-o", join(binDir, executable), "./services/agent/cmd/agent");

const result = spawnSync(
  "go",
  goArgs,
  {
    cwd: root,
    stdio: "inherit",
    env: {
      ...process.env,
      GOOS: selected.goos,
      GOARCH: selected.goarch,
      GOTOOLCHAIN: "local",
      GOCACHE: goCache,
      GOMODCACHE: goModCache,
      CLANG_MODULE_CACHE_PATH: clangCache,
    },
  },
);

if (result.error) {
  throw result.error;
}

if (result.status === 0 && selected.goos === "darwin" && process.platform === "darwin") {
  const signResult = spawnSync("codesign", ["--force", "--sign", "-", join(binDir, executable)], {
    cwd: root,
    stdio: "inherit",
  });
  if (signResult.error) throw signResult.error;
  if (signResult.status !== 0) process.exit(signResult.status ?? 1);
}

process.exit(result.status ?? 1);
