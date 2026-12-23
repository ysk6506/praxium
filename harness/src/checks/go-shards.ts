/**
 * The Go tests in shards (ADR-0258). The CI runs the Go tests as several jobs at once, each on its own runner with its own
 * throwaway PostgreSQL, so that more tests cost more machines and not more minutes. Which package runs in which shard is
 * kept in `backend/ci-shards.json`, balanced by the time each package took in a measured run. A package the file does not
 * name still runs, in the default shard: a new package is never skipped, and the file is regenerated (not hand-edited) to
 * balance it.
 *
 * A package that alone takes too much of a shard is split by the names of its tests (ADR-0265): the tests whose name matches the
 * expression of `splits` run in the shard the entry names (`go test -run`), and every other test of the package in the shard of the
 * package (`go test -skip`), so each test runs exactly once, a new one too. A shard runs its `go test` runs one after another,
 * under the one time limit of a shard.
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
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { findRoot, flag, git, isMain, parseArgs } from "../common";
import { type GoConfig, loadGoConfig } from "./go-config";
import { PACKAGE_TIME_LIMIT_MS, testFailureMessage } from "./go-cover";
import { mergeProfiles, type ShardMeta, type ShardPart } from "./go-results";
import { type GoResult, runTool, TOOL_TIME_LIMIT_MS } from "./go-run";
import { readEvents, type TestEvent, timesNote } from "./go-test-json";

/** The file of the plan, relative to the folder of the Go module. */
export const PLAN_FILE = "ci-shards.json";

export interface PlanEntry {
  /** The shard that runs the package. */
  readonly shard: string;
  /** The time of the package in the measured run, in seconds. */
  readonly seconds: number;
}

/** The part of a package that runs apart from the rest of it: the tests whose name matches, in another run. */
export interface SplitEntry extends PlanEntry {
  /** The `-run` expression of the part, and the `-skip` expression of the rest of the package. */
  readonly tests: string;
}

export interface ShardPlan {
  /** The shards, in order. */
  readonly shards: readonly string[];
  /** The shard that also runs every package the plan does not name. */
  readonly default: string;
  /** Packages by their import path without the module, e.g. `internal/pgstore`. */
  readonly packages: Readonly<Record<string, PlanEntry>>;
  /** The packages split by the names of their tests; `packages` says where the rest of such a package runs. */
  readonly splits?: Readonly<Record<string, SplitEntry>>;
}

const entryText = (e: PlanEntry): string =>
  `"shard": ${JSON.stringify(e.shard)}, "seconds": ${e.seconds}`;

/** The plan as the file keeps it: the shards on one line, a package on one line (the formatter of the repository leaves it so). */
export function formatPlan(plan: ShardPlan): string {
  const rows = Object.entries(plan.packages).map(
    ([name, e]) => `    ${JSON.stringify(name)}: { ${entryText(e)} }`,
  );
  const parts = Object.entries(plan.splits ?? {}).map(
    ([name, e]) =>
      `    ${JSON.stringify(name)}: { "tests": ${JSON.stringify(e.tests)}, ${entryText(e)} }`,
  );
  const splits = parts.length > 0 ? `,\n  "splits": {\n${parts.join(",\n")}\n  }` : "";
  return `{\n  "shards": ${JSON.stringify(plan.shards).replace(/","/g, '", "').replace(/^\[/, "[").replace(/\]$/, "]")},\n  "default": ${JSON.stringify(plan.default)},\n  "packages": {\n${rows.join(",\n")}\n  }${splits}\n}\n`;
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
  return withSplits({ shards, default: raw.default, packages }, raw.splits);
}

/** The plan with the splits of the file, each held to be one that cuts a package in two. */
function withSplits(plan: ShardPlan, splits: ShardPlan["splits"]): ShardPlan {
  const entries = Object.entries(splits ?? {});
  for (const [name, entry] of entries) checkSplit(name, entry, plan.shards, plan.packages);
  return splits && entries.length > 0 ? { ...plan, splits } : plan;
}

/**
 * A split is refused when its rest has no place, or when its expression has a `/`: `-run` and `-skip` then match the levels of
 * subtests apart and are no longer the two halves of the tests.
 */
function checkSplit(
  name: string,
  entry: SplitEntry,
  shards: readonly string[],
  packages: ShardPlan["packages"],
): void {
  if (!packages[name])
    throw new Error(`${PLAN_FILE}: the split package ${name} is not among the packages`);
  if (!shards.includes(entry.shard))
    throw new Error(
      `${PLAN_FILE}: the split of ${name} is in the shard ${entry.shard}, which is not one of the shards`,
    );
  if (typeof entry.tests !== "string" || entry.tests === "" || entry.tests.includes("/"))
    throw new Error(
      `${PLAN_FILE}: the split of ${name} needs "tests", an expression over test names with no "/"`,
    );
  if (typeof entry.seconds !== "number" || !(entry.seconds >= 0))
    throw new Error(`${PLAN_FILE}: the split of ${name} has no time in seconds`);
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
  for (const entry of [...Object.values(plan.packages), ...Object.values(plan.splits ?? {})])
    out.set(entry.shard, (out.get(entry.shard) ?? 0) + entry.seconds);
  return out;
}

function goList(root: string, config: GoConfig): string[] {
  const result = runTool(path.join(root, config.root), "go", ["list", "./..."]);
  if (!result.ok) throw new Error(`go list ./... failed: ${result.stderr.trim()}`);
  return result.stdout.split("\n").filter((l) => l.trim() !== "");
}

/** The arguments of the `go test` of one shard: those of the whole run (go-cover.ts), for the packages of the shard. */
export function shardArgs(
  packages: readonly string[],
  profile: string,
  filter: readonly string[] = [],
): string[] {
  return [
    "test",
    "-count=1",
    "-json",
    `-timeout=${PACKAGE_TIME_LIMIT_MS / 1000}s`,
    `-coverprofile=${profile}`,
    ...filter,
    ...packages,
  ];
}

/** One `go test` of a shard: whole packages, or one part of a split package. */
export interface ShardRun {
  readonly packages: readonly string[];
  readonly part?: Omit<ShardPart, "seconds">;
}

/** The `go test` runs of `shard`: the parts of split packages, each alone, and then the whole packages together. */
export function shardRuns(
  plan: ShardPlan,
  shard: string,
  all: readonly string[],
  module: string,
): ShardRun[] {
  const split = (pkg: string): SplitEntry | undefined =>
    plan.splits?.[pkg.slice(module.length + 1)];
  const part = (pkg: string, mode: "run" | "skip"): ShardRun => ({
    packages: [pkg],
    part: { package: pkg, mode, tests: (split(pkg) as SplitEntry).tests },
  });
  const here = shardPackages(plan, shard, all, module);
  const whole = here.filter((pkg) => !split(pkg));
  return [
    ...all.filter((pkg) => split(pkg)?.shard === shard).map((pkg) => part(pkg, "run")),
    ...here.filter((pkg) => split(pkg)).map((pkg) => part(pkg, "skip")),
    ...(whole.length > 0 ? [{ packages: whole }] : []),
  ];
}

interface RunOutcome {
  readonly result: GoResult;
  readonly seconds: number;
  readonly profile: string;
}

/** Run one `go test` of a shard within what is left of the shard's time limit. */
function runOne(
  root: string,
  config: GoConfig,
  run: ShardRun,
  profile: string,
  left: number,
): RunOutcome {
  const started = performance.now();
  const filter = run.part ? [`-${run.part.mode}`, run.part.tests] : [];
  const result = runTool(
    path.join(root, config.root),
    "go",
    shardArgs(run.packages, profile, filter),
    Math.max(1000, Math.floor(left)),
  );
  const seconds = (performance.now() - started) / 1000;
  const text = existsSync(profile) ? readFileSync(profile, "utf8") : "mode: set\n";
  rmSync(profile, { force: true });
  return { result, seconds, profile: text };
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
  const runs = shardRuns(plan, shard, all, config.module);
  console.log(`shard ${shard}: ${packages.length} packages, ${runs.length} run(s) of go test`);
  mkdirSync(out, { recursive: true });
  const started = performance.now();
  const outcomes = runs.map((run, i) =>
    runOne(
      root,
      config,
      run,
      path.resolve(out, `${shard}.${i}.cover`),
      TOOL_TIME_LIMIT_MS - (performance.now() - started),
    ),
  );
  const seconds = (performance.now() - started) / 1000;
  const endedAt = Date.now();
  const stdout = outcomes.map((o) => o.result.stdout).join("\n");
  writeFileSync(path.join(out, `${shard}.json`), stdout);
  if (outcomes.some((o) => o.result.missing)) {
    console.error("the Go toolchain is not installed");
    return 1;
  }
  // A shard stopped before it wrote a profile still leaves one, so the merge finds a file and the failure is told by the record.
  writeFileSync(path.join(out, `${shard}.cover`), mergeProfiles(outcomes.map((o) => o.profile)));
  const parts = runs.flatMap((run, i) =>
    run.part ? [{ ...run.part, seconds: (outcomes[i] as RunOutcome).seconds }] : [],
  );
  const meta: ShardMeta = {
    shard,
    commit: git(root, "rev-parse", "--verify", "HEAD")?.trim() ?? "",
    packages: [...new Set(runs.flatMap((run) => run.packages))],
    ...(parts.length > 0 ? { parts } : {}),
    seconds,
    ok: outcomes.every((o) => o.result.ok),
    timedOut: outcomes.some((o) => o.result.timedOut),
  };
  writeFileSync(path.join(out, `${shard}.meta.json`), `${JSON.stringify(meta, null, 2)}\n`);
  console.log(timesNote(readEvents(stdout).events, seconds, config.module));
  for (const { result } of outcomes.filter((o) => !o.result.ok))
    console.error(testFailureMessage(config, result, readEvents(result.stdout), endedAt));
  return meta.ok ? 0 : 1;
}

/**
 * The times of the runs a plan is made from: of each package, and of each part of a split package. A part is told by the record
 * beside the events file of its shard; its package event is left out of the package times.
 */
export function planTimes(
  files: readonly string[],
  module: string,
  splits: NonNullable<ShardPlan["splits"]>,
): { packages: Map<string, number>; parts: Map<string, number> } {
  const packages = new Map<string, number>();
  const parts = new Map<string, number>();
  const longest = (into: Map<string, number>, key: string, seconds: number): void => {
    into.set(key, Math.max(seconds, into.get(key) ?? 0));
  };
  for (const file of files) {
    for (const [name, seconds] of timings(readEvents(readFileSync(file, "utf8")).events, module))
      if (!splits[name]) longest(packages, name, seconds);
    for (const part of partsBeside(file))
      longest(
        part.mode === "run" ? parts : packages,
        part.package.slice(module.length + 1),
        part.seconds,
      );
  }
  return { packages, parts };
}

function partsBeside(file: string): readonly ShardPart[] {
  const meta = file.replace(/\.json$/, ".meta.json");
  if (meta === file || !existsSync(meta)) return [];
  return (JSON.parse(readFileSync(meta, "utf8")) as ShardMeta).parts ?? [];
}

/**
 * The plan balanced anew. A part of a split package is balanced like a package; a split none of whose times are in the runs keeps
 * the times the plan has.
 */
export function replan(
  old: ShardPlan,
  packages: ReadonlyMap<string, number>,
  parts: ReadonlyMap<string, number>,
  shards: readonly string[],
): ShardPlan {
  const splits = old.splits ?? {};
  const units = new Map(packages);
  for (const [name, entry] of Object.entries(splits)) {
    units.set(`${name}#`, parts.get(name) ?? entry.seconds);
    units.set(name, packages.get(name) ?? old.packages[name]?.seconds ?? 0);
  }
  const balanced = balance(units, shards);
  if (Object.keys(splits).length === 0) return balanced;
  const placed = Object.entries(balanced.packages).filter(([name]) => !name.endsWith("#"));
  return {
    ...balanced,
    packages: Object.fromEntries(placed),
    splits: Object.fromEntries(
      Object.entries(splits).map(([name, entry]) => [
        name,
        { ...(balanced.packages[`${name}#`] as PlanEntry), tests: entry.tests },
      ]),
    ),
  };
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
  const old = loadPlan(root, config);
  const times = planTimes(files, config.module, old.splits ?? {});
  const want = flag(flags, "shards");
  const numbered = (n: number): string[] => Array.from({ length: n }, (_, i) => `s${i + 1}`);
  const names = want ? (/^\d+$/.test(want) ? numbered(Number(want)) : want.split(",")) : old.shards;
  const plan = replan(old, times.packages, times.parts, names);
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
  const all = goList(root, config);
  for (const run of shardRuns(loadPlan(root, config), shard, all, config.module))
    for (const pkg of run.packages)
      console.log(run.part ? `${pkg} -${run.part.mode} ${run.part.tests}` : pkg);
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
