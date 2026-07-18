import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";

const root = resolve(import.meta.dirname, "..");
const manifest = JSON.parse(readFileSync(resolve(root, "package.json"), "utf8"));
const argumentsList = process.argv.slice(2);
const checkOnly = argumentsList.includes("--check");
const positional = argumentsList.filter((value) => value !== "--check");
const version = positional[0] || manifest.version;
const output = positional[1] ? resolve(positional[1]) : "";
const changelog = readFileSync(resolve(root, "CHANGELOG.md"), "utf8");
const marker = `## [${version}]`;
const sectionStart = changelog.indexOf(marker);
if (sectionStart < 0) throw new Error(`CHANGELOG.md has no release section for ${version}`);
const bodyStart = changelog.indexOf("\n", sectionStart + marker.length);
const nextSection = changelog.indexOf("\n## [", bodyStart + 1);
const body = changelog.slice(bodyStart + 1, nextSection < 0 ? undefined : nextSection).trim();
for (const heading of ["Security", "Compatibility", "Qualification", "Known limitations"]) {
  if (!new RegExp(`^### ${heading}$`, "m").test(body)) {
    throw new Error(`Release ${version} is missing the ${heading} section`);
  }
}

const notes = `# RelayPrint ${version}\n\n${body}\n\n## Downloads and verification\n\nOfficial binaries are the signed assets attached to this GitHub Release. Verify them with \`SHA256SUMS.txt\` and GitHub artifact attestations before installation. See [release qualification](https://github.com/jacobcalvyn/RelayPrint/blob/v${version}/docs/release-qualification.md) and [upgrade instructions](https://github.com/jacobcalvyn/RelayPrint/blob/v${version}/UPGRADING.md).\n`;
if (output) writeFileSync(output, notes, "utf8");
else if (!checkOnly) process.stdout.write(notes);
