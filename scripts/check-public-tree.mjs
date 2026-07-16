import { readdirSync, readFileSync, statSync } from "node:fs";
import { extname, relative, resolve, sep } from "node:path";

const root = resolve(import.meta.dirname, "..");
const excludedDirectories = new Set([
  ".cache",
  ".git",
  ".idea",
  ".playwright-cli",
  ".vscode",
  "coverage",
  "dist",
  "node_modules",
  "output",
  "release",
]);
const excludedPaths = new Set(["apps/desktop/resources/bin"]);
const textExtensions = new Set([
  "",
  ".cjs",
  ".css",
  ".go",
  ".html",
  ".js",
  ".json",
  ".jsx",
  ".md",
  ".mjs",
  ".nsh",
  ".sum",
  ".svg",
  ".toml",
  ".ts",
  ".tsx",
  ".txt",
  ".yaml",
  ".yml",
]);
const forbiddenNames = [
  /^\.env(?:\..+)?$/i,
  /\.(?:db|key|log|p12|pem|pfx|sqlite|sqlite3)(?:-.+)?$/i,
];
const secretPatterns = [
  { name: "private key", pattern: new RegExp(["-----BEGIN ", "(?:RSA |EC |OPENSSH )?", "PRIVATE KEY-----"].join("")) },
  { name: "GitHub token", pattern: new RegExp(["\\bgh", "[pousr]_[A-Za-z0-9]{20,}\\b"].join("")) },
  { name: "GitHub fine-grained token", pattern: new RegExp(["\\bgithub", "_pat_[A-Za-z0-9_]{40,}\\b"].join("")) },
  { name: "AWS access key", pattern: new RegExp(["\\bAK", "IA[0-9A-Z]{16}\\b"].join("")) },
  { name: "Slack token", pattern: new RegExp(["\\bxox", "[baprs]-[A-Za-z0-9-]{20,}\\b"].join("")) },
];

const findings = [];
let checkedFiles = 0;

function normalizedRelativePath(path) {
  return relative(root, path).split(sep).join("/");
}

function shouldExclude(path) {
  const relativePath = normalizedRelativePath(path);
  if (excludedPaths.has(relativePath)) return true;
  return relativePath.split("/").some((part) => excludedDirectories.has(part));
}

function inspectFile(path) {
  const relativePath = normalizedRelativePath(path);
  const name = relativePath.split("/").at(-1) ?? relativePath;
  const isExampleEnvironment = name.toLowerCase() === ".env.example";

  if (!isExampleEnvironment && forbiddenNames.some((pattern) => pattern.test(name))) {
    findings.push(`${relativePath}: forbidden runtime or secret-bearing file type`);
  }

  const metadata = statSync(path);
  if (metadata.size > 2 * 1024 * 1024 || !textExtensions.has(extname(name).toLowerCase())) return;

  const contents = readFileSync(path, "utf8");
  for (const { name: findingName, pattern } of secretPatterns) {
    if (pattern.test(contents)) findings.push(`${relativePath}: possible ${findingName}`);
  }
}

function walk(directory) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const path = resolve(directory, entry.name);
    if (shouldExclude(path)) continue;
    if (entry.isDirectory()) {
      walk(path);
      continue;
    }
    if (!entry.isFile()) continue;
    checkedFiles += 1;
    inspectFile(path);
  }
}

walk(root);

if (findings.length > 0) {
  console.error("Public-tree check failed:");
  for (const finding of findings) console.error(`- ${finding}`);
  process.exit(1);
}

console.log(`Public-tree check passed (${checkedFiles} source files inspected).`);
