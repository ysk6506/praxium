/**
 * Copies of the harness and of the kernel that another repository keeps too (TD-0001, ADR-0002): a change to one copy has to reach
 * the other, or the same rule is kept two ways. This cannot be a check across two repositories, so the change says what happens
 * to it, in the ledger docs/exec-plans/upstream-ledger.yaml, and the cleanup job carries what waits (AGENTS.md).
 *
 * UPS001 a path listed in harness/config/shared-paths.txt changed (vs --base) and the change did not add or edit the ledger
 * UPS002 an entry of the ledger is not well formed: an ADR number, a state of to_port | ported | local, a ref for `ported`,
 *        a note for `local` and for `to_port` (what to carry over and why it is not carried already)
 *
 * `to_port` is a state, not a failure: the entry waits in `pnpm tsx harness/src/checks/upstream.ts queue` until the cleanup job
 * has carried the change over and written `ported` with the commit it reached in the other repository.
 */
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import {
  findRoot,
  finish,
  flag,
  isMain,
  loadYaml,
  parseArgs,
  type Violation,
  violation,
} from "../common";
import { matchesGlob } from "../files";
import { changedFiles } from "./protected";

export const LEDGER = "docs/exec-plans/upstream-ledger.yaml";
const PATTERNS = "harness/config/shared-paths.txt";
const STATES = ["to_port", "ported", "local"];

interface Entry {
  readonly adr?: unknown;
  readonly state?: unknown;
  readonly ref?: unknown;
  readonly note?: unknown;
  readonly paths?: unknown;
}

export function sharedPatterns(root: string): string[] {
  const file = path.join(root, PATTERNS);
  if (!existsSync(file)) return [];
  return readFileSync(file, "utf8")
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith("#"));
}

export function loadLedger(root: string): Entry[] {
  const file = path.join(root, LEDGER);
  if (!existsSync(file)) return [];
  const data = loadYaml<{ entries?: Entry[] } | null>(file);
  return Array.isArray(data?.entries) ? data.entries : [];
}

const text = (value: unknown): string => (typeof value === "string" ? value.trim() : "");

/** UPS002 over the entries of the ledger. */
export function checkLedger(root: string): Violation[] {
  const problem = (n: number, message: string, fix: string): Violation =>
    violation("UPS002", LEDGER, 0, `entry ${n + 1}: ${message}`, fix);
  return loadLedger(root).flatMap((entry, n) => {
    const out: Violation[] = [];
    if (!/^\d{4}$/.test(text(entry.adr)))
      out.push(problem(n, "adr is not a four digit ADR number", 'Write adr: "0246".'));
    if (!STATES.includes(text(entry.state)))
      out.push(problem(n, `state is not one of ${STATES.join(", ")}`, "Choose one of the states."));
    if (text(entry.state) === "ported" && !text(entry.ref))
      out.push(
        problem(
          n,
          "a ported entry has no ref",
          "Write ref: the commit of the other repository it reached.",
        ),
      );
    if (text(entry.state) !== "ported" && !text(entry.note))
      out.push(
        problem(
          n,
          "the entry has no note",
          "Say what to carry over, or why this change stays here.",
        ),
      );
    return out;
  });
}

/** UPS001: a change of the shared paths that leaves the ledger as it was. */
export function checkDiff(root: string, base: string): Violation[] {
  const patterns = sharedPatterns(root);
  const changes = changedFiles(root, base);
  if (changes.some(([, file]) => file === LEDGER)) return [];
  const hit = changes.find(([, file]) => patterns.some((p) => matchesGlob(file, p)));
  return hit
    ? [
        violation(
          "UPS001",
          hit[1],
          0,
          `a path shared with another repository changed (${hit[1]}) and the change says nothing about it in the ledger`,
          `Add an entry to ${LEDGER}: state to_port (to carry over), ported (with ref) or local (this repository only), with a note.`,
        ),
      ]
    : [];
}

/** The entries that wait to be carried over. */
export const queue = (root: string): Entry[] =>
  loadLedger(root).filter((entry) => text(entry.state) === "to_port");

export function run(root: string, base?: string): Violation[] {
  return [...checkLedger(root), ...(base ? checkDiff(root, base) : [])];
}

export function main(argv: readonly string[], out: (line: string) => void = console.log): number {
  const { positional, flags } = parseArgs(argv);
  const root = findRoot(flag(flags, "root"));
  if (positional[0] === "queue") {
    const waiting = queue(root);
    for (const entry of waiting) out(`ADR-${text(entry.adr)}: ${text(entry.note)}`);
    out(`${waiting.length} entries wait to be carried over`);
    return 0;
  }
  return finish("upstream", run(root, flag(flags, "base")), out);
}

if (isMain(import.meta.url)) process.exit(main(process.argv.slice(2)));
