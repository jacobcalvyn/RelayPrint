import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { basename, join, relative, resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const outputPath = join(root, "THIRD_PARTY_NOTICES.txt");
const licenseNames = /^(?:licen[cs]e|copying|notice)(?:[._-].*)?$/i;

function normalizeLicenseText(value) {
  return value.replace(/\r\n?/g, "\n").replace(/[ \t]+$/gm, "").trim();
}

function readLicenseFiles(directory) {
  if (!directory || !existsSync(directory)) return [];
  return readdirSync(directory, { withFileTypes: true })
    .filter((entry) => entry.isFile() && licenseNames.test(entry.name))
    .sort((left, right) => left.name.localeCompare(right.name))
    .map((entry) => ({ name: entry.name, text: normalizeLicenseText(readFileSync(join(directory, entry.name), "utf8")) }))
    .filter((entry) => entry.text.length > 0);
}

const standardLicenseText = {
  MIT: `Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.`,
  "Apache-2.0": normalizeLicenseText(readFileSync(join(root, "LICENSE"), "utf8")),
  WTFPL: `DO WHAT THE FUCK YOU WANT TO PUBLIC LICENSE
Version 2, December 2004

Everyone is permitted to copy and distribute verbatim or modified copies of
this license document, and changing it is allowed as long as the name is changed.

DO WHAT THE FUCK YOU WANT TO PUBLIC LICENSE
TERMS AND CONDITIONS FOR COPYING, DISTRIBUTION AND MODIFICATION

0. You just DO WHAT THE FUCK YOU WANT TO.`,
};

function resolvedLicenseFiles(directory, manifest) {
  const files = readLicenseFiles(directory);
  if (files.length > 0) return files;
  const declared = typeof manifest.license === "string" ? manifest.license : "";
  const fallback = standardLicenseText[declared];
  if (!fallback) return [];
  const author = typeof manifest.author === "string" ? manifest.author : manifest.author?.name;
  const attribution = author ? `Upstream author metadata: ${author}\n\n` : "";
  return [{ name: `${declared}-SPDX-FALLBACK.txt`, text: `${attribution}${fallback}` }];
}

function packageDirectories(nodeModules, result = new Map(), visited = new Set()) {
  if (!existsSync(nodeModules)) return result;
  const canonical = realpathSync(nodeModules);
  if (visited.has(canonical)) return result;
  visited.add(canonical);
  for (const entry of readdirSync(nodeModules, { withFileTypes: true })) {
    if (!entry.isDirectory() || entry.name.startsWith(".")) continue;
    const entryPath = join(nodeModules, entry.name);
    const candidates = entry.name.startsWith("@")
      ? readdirSync(entryPath, { withFileTypes: true }).filter((child) => child.isDirectory()).map((child) => join(entryPath, child.name))
      : [entryPath];
    for (const packageDir of candidates) {
      const manifestPath = join(packageDir, "package.json");
      if (!existsSync(manifestPath)) continue;
      const manifest = JSON.parse(readFileSync(manifestPath, "utf8"));
      if (!manifest.name || !manifest.version || manifest.private) continue;
      result.set(`${manifest.name}@${manifest.version}:${realpathSync(packageDir)}`, { directory: packageDir, manifest });
      packageDirectories(join(packageDir, "node_modules"), result, visited);
    }
  }
  return result;
}

function parseJSONStream(value) {
  const items = [];
  let depth = 0;
  let start = -1;
  let string = false;
  let escaped = false;
  for (let index = 0; index < value.length; index += 1) {
    const char = value[index];
    if (string) {
      if (escaped) escaped = false;
      else if (char === "\\") escaped = true;
      else if (char === '"') string = false;
      continue;
    }
    if (char === '"') string = true;
    else if (char === "{") {
      if (depth === 0) start = index;
      depth += 1;
    } else if (char === "}") {
      depth -= 1;
      if (depth === 0 && start >= 0) {
        items.push(JSON.parse(value.slice(start, index + 1)));
        start = -1;
      }
    }
  }
  return items;
}

function formatEntry(ecosystem, name, version, declaredLicense, source, licenseFiles) {
  const lines = ["=".repeat(80), `${name} ${version}`, `Ecosystem: ${ecosystem}`];
  if (declaredLicense) lines.push(`Declared license: ${declaredLicense}`);
  if (source) lines.push(`Source: ${source}`);
  for (const license of licenseFiles) lines.push("", `--- ${license.name} ---`, "", license.text);
  return lines.join("\n");
}

const entries = [];
const missing = [];
for (const { directory, manifest } of packageDirectories(join(root, "node_modules")).values()) {
  const licenses = resolvedLicenseFiles(directory, manifest);
  if (licenses.length === 0) missing.push(`npm ${manifest.name}@${manifest.version}`);
  const repository = typeof manifest.repository === "string" ? manifest.repository : manifest.repository?.url;
  entries.push({
    key: `npm:${manifest.name}@${manifest.version}`,
    text: formatEntry("npm", manifest.name, manifest.version, manifest.license, repository ?? manifest.homepage, licenses),
  });
}

const goOutput = execFileSync("go", ["list", "-deps", "-test", "-json", "./services/agent/..."], { cwd: root, encoding: "utf8" });
const seenGoModules = new Set();
for (const module of parseJSONStream(goOutput)) {
  const dependency = module.Module;
  if (!dependency?.Path || !dependency.Version || !dependency.Dir || dependency.Main) continue;
  const key = `go:${dependency.Path}@${dependency.Version}`;
  if (seenGoModules.has(key)) continue;
  seenGoModules.add(key);
  const licenses = readLicenseFiles(dependency.Dir);
  if (licenses.length === 0) missing.push(`Go ${dependency.Path}@${dependency.Version}`);
  entries.push({
    key,
    text: formatEntry("Go module", dependency.Path, dependency.Version, "See bundled license text", null, licenses),
  });
}

if (missing.length > 0) {
  throw new Error(`Missing license or notice text for:\n- ${missing.sort().join("\n- ")}`);
}

entries.sort((left, right) => left.key.localeCompare(right.key));
const header = `RelayPrint third-party notices\n\nGenerated by scripts/${basename(import.meta.filename)}.\nDo not edit this file manually. Regenerate it after dependency changes.\n\nRelayPrint itself is licensed under Apache-2.0. This document records license and notice text supplied by third-party dependencies; it does not replace their authoritative upstream terms.`;
writeFileSync(outputPath, `${header}\n\n${entries.map((entry) => entry.text).join("\n\n")}\n`, "utf8");
console.log(`Wrote ${relative(root, outputPath)} with ${entries.length} dependency entries.`);
