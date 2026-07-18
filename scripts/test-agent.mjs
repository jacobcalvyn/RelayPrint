import { spawnSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join, resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const goCache = join(root, ".cache", "go-build");
const goModCache = join(root, ".cache", "go-mod");
const clangCache = join(root, ".cache", "clang");
mkdirSync(goCache, { recursive: true });
mkdirSync(goModCache, { recursive: true });
mkdirSync(clangCache, { recursive: true });

const goArgs = ["test"];
if (process.platform === "darwin") {
  goArgs.push("-ldflags=-linkmode=external");
}
goArgs.push(process.argv[2] ?? "./services/agent/...");

const result = spawnSync("go", goArgs, {
  cwd: root,
  stdio: "inherit",
  env: {
    ...process.env,
    GOTOOLCHAIN: "local",
    GOCACHE: goCache,
    GOMODCACHE: goModCache,
    CLANG_MODULE_CACHE_PATH: clangCache,
    RELAYPRINT_SECRET_BACKEND: "file",
  },
});

if (result.error) throw result.error;
process.exit(result.status ?? 1);
