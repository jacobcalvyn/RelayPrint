import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { basename, join, resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const desktopManifest = JSON.parse(readFileSync(join(root, "apps/desktop/package.json"), "utf8"));
const rootManifest = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
if (desktopManifest.version !== rootManifest.version) throw new Error("Root and desktop package versions differ");

const requiredLegal = ["LICENSE.txt", "NOTICE.txt", "THIRD_PARTY_NOTICES.txt", "PRIVACY.md"];
const sourceLegal = ["LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.txt", "PRIVACY.md"];
const argumentsList = process.argv.slice(2);
const writeIndex = argumentsList.indexOf("--write-checksums");
const writeChecksums = writeIndex >= 0;
if (writeChecksums) argumentsList.splice(writeIndex, 1);
const inputs = argumentsList.map((input) => resolve(input));

if (inputs.length === 0) {
  throw new Error("At least one unpacked directory or release artifact is required");
}

for (const name of sourceLegal) {
  const path = join(root, name);
  if (!existsSync(path) || !statSync(path).isFile() || statSync(path).size === 0) {
    throw new Error(`Required release metadata is missing or empty: ${name}`);
  }
}

function walk(directory) {
  const result = [];
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const path = join(directory, entry.name);
    if (entry.isDirectory()) result.push(...walk(path));
    else if (entry.isFile()) result.push(path);
  }
  return result;
}

function verifyUnpacked(directory) {
	const rawFiles = walk(directory);
	for (const name of requiredLegal) {
		const legalFile = rawFiles.find((path) => {
			const normalized = path.replaceAll("\\", "/");
			return normalized.endsWith(`/resources/legal/${name}`) || normalized.endsWith(`/Contents/Resources/legal/${name}`);
		});
		if (!legalFile || statSync(legalFile).size === 0) {
      throw new Error(`${basename(directory)} is missing packaged legal/${name}`);
    }
  }
	const normalizedDirectory = directory.replaceAll("\\", "/");
	if (normalizedDirectory.endsWith("/mac-arm64") || normalizedDirectory.endsWith("/mac-x64")) {
		const expectedArch = normalizedDirectory.endsWith("arm64") ? "arm64" : "x64";
		const plist = rawFiles.find((path) => path.replaceAll("\\", "/").endsWith("/RelayPrint.app/Contents/Info.plist"));
		const main = rawFiles.find((path) => path.replaceAll("\\", "/").endsWith("/Contents/MacOS/RelayPrint"));
		const agent = rawFiles.find((path) => path.replaceAll("\\", "/").endsWith("/Contents/Resources/bin/relayprint-agent"));
		if (!plist || !main || !agent) throw new Error(`${basename(directory)} is missing a macOS executable or Info.plist`);
		const plistText = readFileSync(plist, "utf8");
		if (!new RegExp(`<key>CFBundleShortVersionString</key>\\s*<string>${desktopManifest.version.replaceAll(".", "\\.")}</string>`).test(plistText)) {
			throw new Error(`${basename(directory)} contains an unexpected application version`);
		}
		for (const executable of [main, agent]) verifyBinaryArchitecture(executable, expectedArch);
		verifyAgentBuild(agent);
		return;
	}
	if (normalizedDirectory.endsWith("/win-unpacked")) {
		const main = rawFiles.find((path) => path.replaceAll("\\", "/").endsWith("/RelayPrint.exe"));
		const agent = rawFiles.find((path) => path.replaceAll("\\", "/").endsWith("/resources/bin/relayprint-agent.exe"));
		if (!main || !agent) throw new Error(`${basename(directory)} is missing a Windows executable`);
		for (const executable of [main, agent]) verifyBinaryArchitecture(executable, "x64");
		verifyAgentBuild(agent);
		return;
	}
	throw new Error(`Unrecognized unpacked release directory: ${basename(directory)}`);
}

function verifyAgentBuild(path) {
  const result = spawnSync(path, ["--version"], { encoding: "utf8", windowsHide: true });
  if (result.status !== 0) throw new Error(`${basename(path)} did not report build metadata`);
  let build;
  try {
    build = JSON.parse(result.stdout.trim());
  } catch {
    throw new Error(`${basename(path)} returned invalid build metadata`);
  }
  if (build.version !== desktopManifest.version || !build.commit || build.commit === "unknown" || build.commit.endsWith("-dirty") || !Number.isInteger(build.protocolVersion) || build.protocolVersion < 1) {
    throw new Error(`${basename(path)} contains incomplete or mismatched build metadata`);
  }
}

function verifyBinaryArchitecture(path, expected) {
	const bytes = readFileSync(path);
	if (bytes.length < 64) throw new Error(`${basename(path)} is not a valid executable`);
	let actual = "unknown";
	if (bytes[0] === 0x4d && bytes[1] === 0x5a) {
		const header = bytes.readUInt32LE(0x3c);
		if (header + 6 <= bytes.length && bytes.toString("ascii", header, header + 4) === "PE\0\0") {
			const machine = bytes.readUInt16LE(header + 4);
			actual = machine === 0x014c ? "x86" : machine === 0x8664 ? "x64" : machine === 0xaa64 ? "arm64" : "unknown";
		}
	} else {
		const magic = bytes.readUInt32LE(0);
		if (magic === 0xfeedfacf) {
			const cpu = bytes.readUInt32LE(4);
			actual = cpu === 0x01000007 ? "x64" : cpu === 0x0100000c ? "arm64" : "unknown";
		}
	}
	if (expected === "pe" && actual !== "unknown") return;
	if (actual !== expected) throw new Error(`${basename(path)} has architecture ${actual}; expected ${expected}`);
}

function expectedArtifact(name) {
  const version = desktopManifest.version.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return new RegExp(`^RelayPrint-${version}-(?:macos-(?:arm64|x64)\\.(?:dmg|zip)|windows-(?:x64|arm64)\\.exe)$`).test(name);
}

function verifyArtifact(path) {
  const name = basename(path);
  const bytes = readFileSync(path);
  if (bytes.length < 1024) throw new Error(`Release artifact is empty or invalid: ${path}`);
  if (name.endsWith(".exe")) {
    // NSIS uses a 32-bit launcher even when every bundled application binary
    // targets x64. The unpacked-tree check above verifies the actual payload.
    verifyBinaryArchitecture(path, "pe");
    return;
  }
  if (name.endsWith(".zip")) {
    const localHeader = bytes.readUInt32LE(0);
    const emptyHeader = bytes.readUInt32LE(0) === 0x06054b50;
    const eocdStart = Math.max(0, bytes.length - 65_557);
    const hasEndOfCentralDirectory = bytes.lastIndexOf(Buffer.from([0x50, 0x4b, 0x05, 0x06])) >= eocdStart;
    if ((localHeader !== 0x04034b50 && !emptyHeader) || !hasEndOfCentralDirectory) {
      throw new Error(`${name} is not a valid ZIP archive`);
    }
    return;
  }
  if (name.endsWith(".dmg")) {
    if (bytes.length < 512 || bytes.toString("ascii", bytes.length - 512, bytes.length - 508) !== "koly") {
      throw new Error(`${name} is not a valid UDIF disk image`);
    }
    return;
  }
  throw new Error(`Unsupported release artifact: ${name}`);
}

const checksums = [];
for (const input of inputs) {
  if (!existsSync(input)) throw new Error(`Release input does not exist: ${input}`);
  const metadata = statSync(input);
  if (metadata.isDirectory()) {
    verifyUnpacked(input);
    continue;
  }
  if (!metadata.isFile()) throw new Error(`Release input is not a regular file: ${input}`);
  if (!expectedArtifact(basename(input))) throw new Error(`Unexpected release artifact name: ${basename(input)}`);
  verifyArtifact(input);
  const digest = createHash("sha256").update(readFileSync(input)).digest("hex");
  checksums.push(`${digest}  ${basename(input)}`);
}

if (writeChecksums) {
  if (checksums.length === 0) throw new Error("No release files were supplied for checksums");
  const output = join(process.cwd(), "SHA256SUMS.txt");
  writeFileSync(output, `${checksums.sort().join("\n")}\n`, "utf8");
  console.log(`Wrote ${output}`);
}
console.log(`Release verification passed for ${inputs.length} input(s).`);
