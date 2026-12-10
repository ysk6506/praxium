/**
 * Generate the typed API layer of the web UI from the REST contract (ADR-0035).
 *
 *   pnpm web:gen-api          write apps/web/src/api/generated/*.ts
 *   pnpm web:gen-api --check  fail when the files on disk are not what the contract generates
 *
 * The generator itself is `apps/web/src/api/generator` (pure, no dependencies). This script only reads the contract,
 * formats the text with the repository's formatter and writes it.
 */

import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  CONTRACT_PATH,
  GENERATED_DIR,
  generateBodies,
  type OpenApiDocument,
  renderFile,
} from "../apps/web/src/api/generator/index";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const sha256 = (text: string): string => createHash("sha256").update(text).digest("hex");

function format(file: string, text: string): string {
  const biome = path.join(root, "node_modules/.bin/biome");
  return execFileSync(
    biome,
    ["check", "--write", "--linter-enabled=false", `--stdin-file-path=${file}`],
    {
      cwd: root,
      input: text,
      encoding: "utf8",
    },
  );
}

export function generateAll(): Record<string, string> {
  const contractText = readFileSync(path.join(root, CONTRACT_PATH), "utf8");
  const doc = JSON.parse(contractText) as OpenApiDocument;
  const out: Record<string, string> = {};
  for (const [name, body] of Object.entries(generateBodies(doc))) {
    const formatted = format(`${GENERATED_DIR}/${name}`, body);
    out[`${GENERATED_DIR}/${name}`] = renderFile(formatted, sha256(contractText), sha256);
  }
  return out;
}

/** The numbered pieces (`types-03.ts`, `operations-12.ts`...) that are in the directory but not in this result. */
export function leftoverPieces(wanted: readonly string[], dir: string): string[] {
  if (!existsSync(dir)) return [];
  const names = new Set(wanted.map((file) => path.basename(file)));
  return readdirSync(dir)
    .filter((name) => /-\d+\.ts$/.test(name) && !names.has(name))
    .map((name) => `${GENERATED_DIR}/${name}`);
}

const check = process.argv.includes("--check");
let stale = 0;
const generated = generateAll();
for (const file of leftoverPieces(Object.keys(generated), path.join(root, GENERATED_DIR))) {
  if (check) {
    process.stderr.write(`${file} is left over from another contract; run \`pnpm web:gen-api\`\n`);
    stale++;
  } else {
    unlinkSync(path.join(root, file));
    process.stdout.write(`removed ${file}\n`);
  }
}
for (const [file, text] of Object.entries(generated)) {
  const full = path.join(root, file);
  if (check) {
    if (!existsSync(full) || readFileSync(full, "utf8") !== text) {
      process.stderr.write(
        `${file} is not what the contract generates; run \`pnpm web:gen-api\`\n`,
      );
      stale++;
    }
  } else {
    mkdirSync(path.dirname(full), { recursive: true });
    writeFileSync(full, text);
    process.stdout.write(`wrote ${file}\n`);
  }
}
process.exit(stale === 0 ? 0 : 1);
