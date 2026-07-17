import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const manifest = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
const lock = JSON.parse(readFileSync(join(root, "package-lock.json"), "utf8"));
const output = resolve(process.argv[2] ?? join(root, "output", "RelayPrint.spdx.json"));

function parseJSONStream(value) {
  const result = [];
  let depth = 0;
  let start = -1;
  let inString = false;
  let escaped = false;
  for (let index = 0; index < value.length; index += 1) {
    const char = value[index];
    if (inString) {
      if (escaped) escaped = false;
      else if (char === "\\") escaped = true;
      else if (char === '"') inString = false;
      continue;
    }
    if (char === '"') inString = true;
    else if (char === "{") {
      if (depth === 0) start = index;
      depth += 1;
    } else if (char === "}") {
      depth -= 1;
      if (depth === 0 && start >= 0) result.push(JSON.parse(value.slice(start, index + 1)));
    }
  }
  return result;
}

function spdxID(key) {
  return `SPDXRef-${createHash("sha256").update(key).digest("hex").slice(0, 20)}`;
}

function license(value) {
  return typeof value === "string" && /^[A-Za-z0-9.+()\-\s]+$/.test(value) ? value : "NOASSERTION";
}

function npmName(path, metadata) {
  if (metadata.name) return metadata.name;
  const marker = "node_modules/";
  return path.includes(marker) ? path.slice(path.lastIndexOf(marker) + marker.length) : "relayprint";
}

function npmPurlName(name) {
  if (!name.startsWith("@")) return encodeURIComponent(name);
  const separator = name.indexOf("/");
  if (separator < 2) return encodeURIComponent(name);
  return `%40${encodeURIComponent(name.slice(1, separator))}/${encodeURIComponent(name.slice(separator + 1))}`;
}

const packages = [];
const seen = new Set();
function addPackage(key, name, version, declaredLicense, purl) {
  if (!name || !version || seen.has(key)) return;
  seen.add(key);
  packages.push({
    SPDXID: spdxID(key),
    name,
    versionInfo: version,
    downloadLocation: "NOASSERTION",
    filesAnalyzed: false,
    licenseConcluded: "NOASSERTION",
    licenseDeclared: license(declaredLicense),
    copyrightText: "NOASSERTION",
    externalRefs: [{ referenceCategory: "PACKAGE-MANAGER", referenceType: "purl", referenceLocator: purl }],
  });
}

const rootID = spdxID(`project:${manifest.name}@${manifest.version}`);
addPackage(`project:${manifest.name}@${manifest.version}`, "RelayPrint", manifest.version, manifest.license, `pkg:github/jacobcalvyn/RelayPrint@${encodeURIComponent(manifest.version)}`);
for (const [path, metadata] of Object.entries(lock.packages ?? {})) {
  if (!path || !metadata?.version) continue;
  const name = npmName(path, metadata);
  addPackage(`npm:${name}@${metadata.version}`, name, metadata.version, metadata.license, `pkg:npm/${npmPurlName(name)}@${encodeURIComponent(metadata.version)}`);
}

const goOutput = execFileSync("go", ["list", "-deps", "-test", "-json", "./services/agent/..."], { cwd: root, encoding: "utf8" });
for (const item of parseJSONStream(goOutput)) {
  const module = item.Module;
  if (module?.Main || !module?.Path || !module.Version) continue;
  addPackage(`go:${module.Path}@${module.Version}`, module.Path, module.Version, "NOASSERTION", `pkg:golang/${module.Path}@${encodeURIComponent(module.Version)}`);
}

packages.sort((left, right) => `${left.name}@${left.versionInfo}`.localeCompare(`${right.name}@${right.versionInfo}`));
const namespaceHash = createHash("sha256").update(JSON.stringify(packages)).digest("hex").slice(0, 20);
const document = {
  spdxVersion: "SPDX-2.3",
  dataLicense: "CC0-1.0",
  SPDXID: "SPDXRef-DOCUMENT",
  name: `RelayPrint-${manifest.version}`,
  documentNamespace: `https://spdx.org/spdxdocs/RelayPrint-${manifest.version}-${namespaceHash}`,
  creationInfo: {
    created: new Date().toISOString().replace(/\.\d{3}Z$/, "Z"),
    creators: ["Tool: RelayPrint scripts/generate-sbom.mjs"],
  },
  documentDescribes: [rootID],
  packages,
  relationships: packages
    .filter((item) => item.SPDXID !== rootID)
    .map((item) => ({ spdxElementId: rootID, relationshipType: "DEPENDS_ON", relatedSpdxElement: item.SPDXID })),
};

mkdirSync(dirname(output), { recursive: true });
writeFileSync(output, `${JSON.stringify(document, null, 2)}\n`, "utf8");
console.log(`Wrote ${output} with ${packages.length} packages.`);
