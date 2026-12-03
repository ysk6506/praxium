/**
 * The Go half of the quality table (ADR-0023). A Go unit is a row named `go:<unit>`, the same key its coverage floor
 * has in coverage-floor.json, so a TypeScript `core.kernel` and a Go `core.kernel` stay two rows. The rubric is the
 * one of quality.ts; this file measures its inputs on Go code from the same sources the Go checks use (go-lex.ts,
 * go-ignores.ts) with the same limits (debt.yaml).
 *
 * A measured value that does not exist stays unknown: a unit the coverage record has no `go:<unit>` entry for is
 * "모름", never a guess. Coverage of a Go unit is statements; of a TypeScript unit it is lines plus branches.
 *
 * Go coverage is measured once, by the coverage check of `run-all --with-coverage`, which leaves it in
 * GO_SUMMARY_FILE; the record reads that file and never runs `go test` again (ADR-0155).
 */
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { git } from "../common";
import type { Limits } from "./debt-measure";
import { type GoConfig, type GoFile, goFiles, unitOfPath } from "./go-config";
import { type GoTestRun, runTests } from "./go-cover";
import { collect } from "./go-ignores";
import { funcsOf, lineCount } from "./go-lex";

export const goLabel = (unit: string): string => `go:${unit}`;

/** The table label of the Go unit a file belongs to; undefined for a file outside every unit. */
export function labelOfFile(config: GoConfig, file: string): string | undefined {
  const unit = unitOfPath(config, file);
  return unit ? goLabel(unit.name) : undefined;
}

export interface Counts {
  near: number;
  over: number;
}

/** Near and over counts of one file: the file itself and each of its functions. */
function sizeOf(file: GoFile, limits: Limits, share: number): Counts {
  const lines = lineCount(file.text);
  const found = {
    near: lines > limits.max_file_lines * share ? 1 : 0,
    over: lines > limits.max_file_lines ? 1 : 0,
  };
  for (const fn of funcsOf(file.code)) {
    const over =
      fn.lines > limits.max_function_lines ||
      fn.complexity > limits.max_complexity ||
      fn.params > limits.max_params;
    const near =
      fn.lines > limits.max_function_lines * share || fn.complexity > limits.max_complexity * share;
    if (over || near) found.near++;
    if (over) found.over++;
  }
  return found;
}

/** Files and functions of production Go code that are above `share` of a limit, and those over a limit. */
export function sizeCounts(
  root: string,
  config: GoConfig,
  limits: Limits,
  share: number,
): Map<string, Counts> {
  const out = new Map<string, Counts>();
  for (const file of goFiles(root, config).filter((f) => !f.isTest)) {
    const label = labelOfFile(config, file.path);
    if (!label) continue;
    const found = sizeOf(file, limits, share);
    const bucket = out.get(label) ?? { near: 0, over: 0 };
    out.set(label, { near: bucket.near + found.near, over: bucket.over + found.over });
  }
  return out;
}

/** Switched-off checks of Go code per unit: directives and skipped tests (GOIGN*). */
export function ignoreCounts(root: string, config: GoConfig): Map<string, number> {
  const out = new Map<string, number>();
  for (const s of collect(root, config)) {
    const label = labelOfFile(config, s.file) ?? "";
    out.set(label, (out.get(label) ?? 0) + 1);
  }
  return out;
}

/** `[TD id, unit label]` for every debt id a Go comment cites; the label is undefined outside every unit. */
export function markerUnits(root: string, config: GoConfig): Array<[string, string | undefined]> {
  const out: Array<[string, string | undefined]> = [];
  for (const file of goFiles(root, config)) {
    const label = labelOfFile(config, file.path);
    for (const tok of file.toks)
      if (tok.kind === "comment")
        for (const id of tok.text.match(/TD-\d{4}/g) ?? []) out.push([id, label]);
  }
  return out;
}

/**
 * Where the coverage check leaves the Go coverage it measured, next to the summary vitest writes for TypeScript.
 * `coverage/` is not committed.
 */
export const GO_SUMMARY_FILE = "coverage/go-coverage-summary.json";

/** What GO_SUMMARY_FILE holds. */
export interface GoCoverageSummary {
  /** The commit the tests ran on (`git rev-parse HEAD` when they started). */
  readonly commit: string;
  /** Statement coverage per Go unit, as the record keeps it. */
  readonly units: Readonly<Record<string, number>>;
}

/** The record's values for one run: each unit under `go:<unit>`, its percentage rounded to two decimals. */
function recordValues(units: GoTestRun["units"]): Record<string, number> {
  return Object.fromEntries(
    [...units].map(([unit, c]) => [goLabel(unit), Math.round(c.percent * 100) / 100]),
  );
}

/** The commit checked out at `root`; undefined outside a git checkout or before its first commit. */
function headOf(root: string): string | undefined {
  const out = git(root, "rev-parse", "--verify", "HEAD")?.trim();
  return out && /^[0-9a-f]{40,64}$/.test(out) ? out : undefined;
}

/**
 * Run every Go test once, as the coverage check does, and leave what it measured for the record. The summary of an
 * earlier run is removed before the tests start, so a run that fails, is stopped or has no commit to name leaves
 * none and no old value can be recorded. The run and its result are those of `runTests`, unchanged.
 */
export function runTestsAndKeep(root: string, config: GoConfig): GoTestRun {
  const file = path.join(root, GO_SUMMARY_FILE);
  rmSync(file, { force: true });
  const commit = headOf(root);
  const run = runTests(root, config);
  if (run.violations.length === 0 && commit !== undefined) {
    const summary: GoCoverageSummary = { commit, units: recordValues(run.units) };
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(file, `${JSON.stringify(summary, null, 2)}\n`);
  }
  return run;
}

const AGAIN = "run `pnpm tsx harness/src/run-all.ts --with-coverage` on this commit first";

function jsonOf(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

function parseSummary(text: string): GoCoverageSummary {
  const raw = jsonOf(text) as Partial<GoCoverageSummary> | null | undefined;
  const units = raw?.units;
  const ok =
    typeof raw?.commit === "string" &&
    typeof units === "object" &&
    units !== null &&
    !Array.isArray(units) &&
    Object.values(units).every((v) => typeof v === "number" && Number.isFinite(v));
  if (!ok)
    throw new Error(
      `${GO_SUMMARY_FILE} must look like {"commit": "<sha>", "units": {"go:core.model": 97.4}}; ${AGAIN}`,
    );
  return raw as GoCoverageSummary;
}

/**
 * Statement coverage per Go unit under `go:<unit>`, as the coverage check measured it on this commit. Never runs
 * `go test`: without a summary, with one measured on another commit, or with a malformed one it throws, the way a
 * missing TypeScript summary does, so nothing is measured a second time and no old value is used.
 */
export function coverageRecord(root: string): Record<string, number> {
  const file = path.join(root, GO_SUMMARY_FILE);
  if (!existsSync(file))
    throw new Error(`Go coverage could not be measured: ${GO_SUMMARY_FILE} is missing; ${AGAIN}`);
  const summary = parseSummary(readFileSync(file, "utf8"));
  const head = headOf(root);
  if (summary.commit !== head)
    throw new Error(
      `Go coverage could not be measured: ${GO_SUMMARY_FILE} was measured on ${summary.commit}, but HEAD is ${head ?? "unknown"}; ${AGAIN}`,
    );
  return { ...summary.units };
}
