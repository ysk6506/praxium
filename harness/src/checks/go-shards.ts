/**
 * The Go tests in shards (ADR-0258). The CI runs the Go tests as several jobs at once, each on its own runner with its own
 * throwaway PostgreSQL, so that more tests cost more machines and not more minutes. Which package runs in which shard is
 * kept in `backend/ci-shards.json`, balanced by the time each package took in a measured run. A package the file does not
 * name still runs, in the default shard: a new package is never skipped, and the file is regenerated (not hand-edited) to
 * balance it.
 *
 *   go-shards.ts shards                         the shard names, as JSON (the matrix of the CI job reads them)
 *   go-shards.ts list <shard>                   the packages of a shard
 *   go-shards.ts run <shard> --out <folder>     run a shard: events, coverage profile and record in the folder (go-results.ts)
 *   go-shards.ts plan <go test -json file>...   balance the packages by the times in these runs; --shards <names or number>,
 *                                               --write puts the plan in the file (otherwise it is printed)
 *
 * The limits of one shard are those of one `go test` run of the harness (go-cover.ts, go-run.ts): 900 s for the shard and 840 s
 * for a package, unchanged (ADR-0258).
 */
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { findRoot, flag, git, isMain, parseArgs } from "../common";
import { type GoConfig, loadGoConfig } from "./go-config";
import { PACKAGE_TIME_LIMIT_MS, testFailureMessage } from "./go-cover";
import type { ShardMeta } from "./go-results";
import { runTool, TOOL_TIME_LIMIT_MS } from "./go-run";
import { readEvents, type TestEvent, timesNote } from "./go-test-json";

/** The file of the plan, relative to the folder of the Go module. */
export const PLAN_FILE = "ci-shards.json";

export interface PlanEntry {
  /** The shard that runs the package. */
  readonly shard: string;
  /** The time of the package in the measured run, in seconds. */
  readonly seconds: number;
}

export interface ShardPlan {
  /** The shards, in order. */
  readonly shards: readonly string[];
  /** The shard that also runs every package the plan does not name. */
  readonly default: string;
  /** Packages by their import path without the module, e.g. `internal/pgstore`. */
  readonly packages: Readonly<Record<string, PlanEntry>>;
}

/** The plan as the file keeps it: the shards on one line, a package on one line (the formatter of the repository leaves it so). */
export function formatPlan(plan: ShardPlan): string {
  const rows = Object.entries(plan.packages).map(
    ([name, e]) =>
      `    ${JSON.stringify(name)}: { "shard": ${JSON.stringify(e.shard)}, "seconds": ${e.seconds} }`,
  );
  return `{\n  "shards": ${JSON.stringify(plan.shards).replace(/","/g, '", "').replace(/^\[/, "[").replace(/\]$/, "]")},\n  "default": ${JSON.stringify(plan.default)},\n  "packages": {\n${rows.join(",\n")}\n  }\n}\n`;
}

export function planPath(root: string, config: GoConfig): string {
  return path.join(root, config.root, PLAN_FILE);
}

/** The plan in the file; an error that says what is wrong with it. */
export function parsePlan(text: string): ShardPlan {
  const raw = JSON.parse(text) as Partial<ShardPlan>;
  const shards = raw.shards;
  if (!Array.isArray(shards) || shards.length === 0 || !shards.every((s) => /^[a-z0-9]+$/.test(s)))
    throw new Error(`${PLAN_FILE}: "shards" must be a list of names of letters and digits`);
  if (typeof raw.default !== "string" || !shards.includes(raw.default))
    throw new Error(`${PLAN_FILE}: "default" must be one of the shards`);
  const packages = raw.packages ?? {};
  for (const [name, entry] of Object.entries(packages)) {
    if (!shards.includes(entry.shard))
      throw new Error(
        `${PLAN_FILE}: package ${name} is in the shard ${entry.shard}, which is not one of the shards`,
      );
    if (typeof entry.seconds !== "number" || !(entry.seconds >= 0))
      throw new Error(`${PLAN_FILE}: package ${name} has no time in seconds`);
  }
  return { shards, default: raw.default, packages };
}

export function loadPlan(root: string, config: GoConfig): ShardPlan {
  return parsePlan(readFileSync(planPath(root, config), "utf8"));
}

/** The packages (import paths with the module) that `shard` runs: the ones the plan gives it, longest first, and, for the default shard, those the plan does not name. */
export function shardPackages(
  plan: ShardPlan,
  shard: string,
  all: readonly string[],
  module: string,
): string[] {
  const seconds = (pkg: string): number =>
    plan.packages[pkg.slice(module.length + 1)]?.seconds ?? Number.MAX_VALUE;
  return all
    .filter((pkg) => {
      const entry = plan.packages[pkg.slice(module.length + 1)];
      return entry ? entry.shard === shard : shard === plan.default;
    })
    .sort((a, b) => seconds(b) - seconds(a) || (a < b ? -1 : 1));
}

/** The time of each package in `go test -json` output, in seconds (a package that has no tests is left out). */
export function timings(events: readonly TestEvent[], module: string): Map<string, number> {
  const out = new Map<string, number>();
  for (const e of events) {
    if (!e.Package || e.Test || (e.Action !== "pass" && e.Action !== "fail")) continue;
    if (e.Elapsed === undefined) continue;
    out.set(
      e.Package.startsWith(`${module}/`) ? e.Package.slice(module.length + 1) : e.Package,
      e.Elapsed,
    );
  }
  return out;
}

/**
 * Balance by time: the longest package first, each into the shard with the least time so far (ties: the first shard). The
 * default shard is the one with the least time at the end, as the packages that are not named come to it.
 */
export function balance(times: ReadonlyMap<string, number>, shards: readonly string[]): ShardPlan {
  const load = new Map(shards.map((s) => [s, 0]));
  const packages: Record<string, PlanEntry> = {};
  const order = [...times].sort(([a, x], [b, y]) => y - x || (a < b ? -1 : 1));
  for (const [name, seconds] of order) {
    let best = shards[0] as string;
    for (const s of shards) if ((load.get(s) ?? 0) < (load.get(best) ?? 0)) best = s;
    load.set(best, (load.get(best) ?? 0) + seconds);
    packages[name] = { shard: best, seconds: Math.round(seconds * 10) / 10 };
  }
  const sorted = Object.fromEntries(Object.entries(packages).sort(([a], [b]) => (a < b ? -1 : 1)));
  let light = shards[0] as string;
  for (const s of shards) if ((load.get(s) ?? 0) < (load.get(light) ?? 0)) light = s;
  return { shards, default: light, packages: sorted };
}

/** How much time each shard has in a plan, in seconds. */
export function loads(plan: ShardPlan): Map<string, number> {
  const out = new Map(plan.shards.map((s) => [s, 0]));
  for (const entry of Object.values(plan.packages))
    out.set(entry.shard, (out.get(entry.shard) ?? 0) + entry.seconds);
  return out;
}

function goList(root: string, config: GoConfig): string[] {
  const result = runTool(path.join(root, config.root), "go", ["list", "./..."]);
  if (!result.ok) throw new Error(`go list ./... failed: ${result.stderr.trim()}`);
  return result.stdout.split("\n").filter((l) => l.trim() !== "");
}

/** The arguments of the `go test` of one shard: those of the whole run (go-cover.ts), for the packages of the shard. */
export function shardArgs(packages: readonly string[], profile: string): string[] {
  return [
    "test",
    "-count=1",
    "-json",
    `-timeout=${PACKAGE_TIME_LIMIT_MS / 1000}s`,
    `-coverprofile=${profile}`,
    ...packages,
  ];
}

export function runShard(
  root: string,
  config: GoConfig,
  plan: ShardPlan,
  shard: string,
  out: string,
): number {
  if (!plan.shards.includes(shard)) {
    console.error(`${shard} is not one of the shards: ${plan.shards.join(", ")}`);
    return 2;
  }
  const all = goList(root, config);
  const packages = shardPackages(plan, shard, all, config.module);
  const unnamed = packages.filter((p) => !plan.packages[p.slice(config.module.length + 1)]);
  if (unnamed.length > 0)
    console.log(
      `NOTE coverage [GOTEST007] ${unnamed.length} package(s) are not in ${PLAN_FILE} and ran in the default shard ${plan.default}: ${unnamed.join(", ")}. Regenerate the plan.`,
    );
  console.log(`shard ${shard}: ${packages.length} packages`);
  mkdirSync(out, { recursive: true });
  const started = performance.now();
  const result = runTool(
    path.join(root, config.root),
    "go",
    shardArgs(packages, path.resolve(out, `${shard}.cover`)),
    TOOL_TIME_LIMIT_MS,
  );
  const seconds = (performance.now() - started) / 1000;
  const endedAt = Date.now();
  writeFileSync(path.join(out, `${shard}.json`), result.stdout);
  if (result.missing) {
    console.error("the Go toolchain is not installed");
    return 1;
  }
  // A shard stopped before it wrote a profile still leaves one, so the merge finds a file and the failure is told by the record.
  if (!existsSync(path.join(out, `${shard}.cover`)))
    writeFileSync(path.join(out, `${shard}.cover`), "mode: set\n");
  const meta: ShardMeta = {
    shard,
    commit: git(root, "rev-parse", "--verify", "HEAD")?.trim() ?? "",
    packages,
    seconds,
    ok: result.ok,
    timedOut: result.timedOut,
  };
  writeFileSync(path.join(out, `${shard}.meta.json`), `${JSON.stringify(meta, null, 2)}\n`);
  const stream = readEvents(result.stdout);
  console.log(timesNote(stream.events, seconds, config.module));
  if (!result.ok) {
    console.error(testFailureMessage(config, result, stream, endedAt));
    return 1;
  }
  return 0;
}

const USAGE =
  "usage: go-shards.ts shards | list <shard> | run <shard> --out <folder> | plan <go test -json file>... [--shards N] [--write]";

/** `plan`: balance the packages by the times of the given runs. */
function planCommand(
  root: string,
  config: GoConfig,
  files: readonly string[],
  flags: Map<string, string | true>,
): number {
  const merged = new Map<string, number>();
  for (const file of files)
    for (const [name, seconds] of timings(
      readEvents(readFileSync(file, "utf8")).events,
      config.module,
    ))
      merged.set(name, Math.max(seconds, merged.get(name) ?? 0));
  const want = flag(flags, "shards");
  const numbered = (n: number): string[] => Array.from({ length: n }, (_, i) => `s${i + 1}`);
  const names = want
    ? /^\d+$/.test(want)
      ? numbered(Number(want))
      : want.split(",")
    : loadPlan(root, config).shards;
  const plan = balance(merged, names);
  const text = formatPlan(plan);
  if (flags.has("write")) writeFileSync(planPath(root, config), text);
  else process.stdout.write(text);
  for (const [shard, seconds] of loads(plan))
    console.error(
      `${shard}: ${Math.round(seconds)} s${shard === plan.default ? " (default)" : ""}`,
    );
  return 0;
}

function runCommand(
  root: string,
  config: GoConfig,
  shard: string | undefined,
  out: string | undefined,
): number {
  if (!shard || !out) {
    console.error("usage: go-shards.ts run <shard> --out <folder>");
    return 2;
  }
  return runShard(root, config, loadPlan(root, config), shard, out);
}

function listCommand(root: string, config: GoConfig, shard: string): number {
  for (const pkg of shardPackages(
    loadPlan(root, config),
    shard,
    goList(root, config),
    config.module,
  ))
    console.log(pkg);
  return 0;
}

export function main(argv: readonly string[]): number {
  const { positional, flags } = parseArgs(argv);
  const root = findRoot();
  const config = loadGoConfig(root);
  if (!config) {
    console.error("no Go part in the architecture contract");
    return 2;
  }
  const [command, ...rest] = positional;
  if (command === "shards") {
    console.log(JSON.stringify(loadPlan(root, config).shards));
    return 0;
  }
  if (command === "list") return listCommand(root, config, rest[0] ?? "");
  if (command === "run") return runCommand(root, config, rest[0], flag(flags, "out"));
  if (command === "plan") return planCommand(root, config, rest, flags);
  console.error(USAGE);
  return 2;
}

if (isMain(import.meta.url)) process.exit(main(process.argv.slice(2)));
