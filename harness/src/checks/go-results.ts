/**
 * The results of the Go tests when they were not run by this process but by shard jobs of the CI (ADR-0258): each shard ran
 * its packages once with a coverage profile and left three files in one folder, named by the shard:
 *
 *   <shard>.json        the `go test -json` events
 *   <shard>.cover       the coverage profile
 *   <shard>.meta.json   which commit, which packages, how long, how it ended (`ShardMeta`)
 *
 * The folder is named by the environment variable `PRAXIUM_GO_RESULTS`. Without it the harness runs `go test` itself, as
 * a developer does (go-cover.ts). This file only reads and merges; it runs nothing but `go list`.
 *
 * A result that cannot be trusted is a problem, never a pass: no shard, a shard of another commit, a shard that failed, a
 * package that no shard ran, a package two shards ran. A package split by the names of its tests (ADR-0265, ADR-0267) is run
 * once it has its rest and every part the rest leaves out, each once. A package that the plan does not know still runs, in the
 * default shard (go-shards.ts), and so it is found here like any other.
 */
import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { readEvents, type TestEvent } from "./go-test-json";

/** The environment variable that names the folder of shard results. */
export const RESULTS_ENV = "PRAXIUM_GO_RESULTS";

/** One part of a split package that a shard ran (ADR-0265): the tests `-run` or `-skip` matched by the expression. */
export interface ShardPart {
  /** The import path of the package. */
  readonly package: string;
  readonly mode: "run" | "skip";
  readonly tests: string;
  /** Of a `-run` part: the expressions of the parts cut out before it, which it skips (ADR-0267). */
  readonly before?: string;
  readonly seconds: number;
}

/** What a shard writes next to its events and its profile. */
export interface ShardMeta {
  readonly shard: string;
  /** The commit the shard ran on; empty outside a git checkout. */
  readonly commit: string;
  /** The import paths the shard gave to `go test`. */
  readonly packages: readonly string[];
  /** The parts of split packages among them; a package named here did not run whole. */
  readonly parts?: readonly ShardPart[];
  /** The time of the shard's `go test`, in seconds. */
  readonly seconds: number;
  /** `go test` ended with status 0. */
  readonly ok: boolean;
  readonly timedOut: boolean;
}

export interface Collected {
  readonly metas: readonly ShardMeta[];
  readonly events: readonly TestEvent[];
  /** The events of each shard, by its name: where the time of a slow shard went. */
  readonly byShard: ReadonlyMap<string, readonly TestEvent[]>;
  readonly plain: readonly string[];
  /** The merged coverage profile. */
  readonly profile: string;
  /** What the shards ran at the same time took: the longest of them. */
  readonly seconds: number;
  readonly problems: readonly string[];
}

const BLOCK = /^(.+?:\d+\.\d+,\d+\.\d+) (\d+) (\d+)$/;

/**
 * One profile from several. A block that two profiles have counts once (its statements once, its hits added), so a package that
 * two shards both ran can never count its statements twice. Every profile has one `mode:` line; the merged one has the first.
 */
export function mergeProfiles(texts: readonly string[]): string {
  let mode = "mode: set";
  let modeSeen = false;
  const blocks = new Map<string, [statements: number, hits: number]>();
  for (const text of texts) {
    for (const line of text.split("\n")) {
      if (line.startsWith("mode:")) {
        if (!modeSeen) mode = line.trim();
        modeSeen = true;
        continue;
      }
      const match = BLOCK.exec(line);
      if (!match) continue;
      const entry = blocks.get(match[1] as string) ?? [Number(match[2]), 0];
      entry[1] += Number(match[3]);
      blocks.set(match[1] as string, entry);
    }
  }
  const lines = [...blocks]
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([key, [statements, hits]]) => `${key} ${statements} ${hits}`);
  return `${[mode, ...lines].join("\n")}\n`;
}

function metaOf(file: string): ShardMeta | undefined {
  try {
    const raw = JSON.parse(readFileSync(file, "utf8")) as Partial<ShardMeta>;
    const good =
      typeof raw.shard === "string" &&
      typeof raw.commit === "string" &&
      Array.isArray(raw.packages) &&
      typeof raw.seconds === "number" &&
      typeof raw.ok === "boolean" &&
      typeof raw.timedOut === "boolean";
    return good ? (raw as ShardMeta) : undefined;
  } catch {
    return undefined;
  }
}

/** The packages whose result is in the events: a package-level event that ends it (pass, fail or skip, as for no test files). */
function packagesRun(events: readonly TestEvent[]): Set<string> {
  const ran = new Set<string>();
  for (const event of events) {
    if (event.Package && !event.Test && ["pass", "fail", "skip"].includes(event.Action))
      ran.add(event.Package);
  }
  return ran;
}

interface Gathered {
  metas: ShardMeta[];
  events: TestEvent[];
  byShard: Map<string, TestEvent[]>;
  plain: string[];
  profiles: string[];
  /** The shard that ran each package. */
  owner: Map<string, string>;
  /** The parts of split packages that ran, by package, each with its shard. */
  parts: Map<string, (ShardPart & { shard: string })[]>;
  problems: string[];
}

/** What is wrong with a shard on its own: another commit, a failure, a stop at its time limit. */
function shardProblems(meta: ShardMeta, head: string | undefined): string[] {
  const out: string[] = [];
  if (meta.commit && head && meta.commit !== head)
    out.push(`shard ${meta.shard} ran on ${meta.commit}, but the checkout is ${head}`);
  if (!meta.ok)
    out.push(
      meta.timedOut
        ? `shard ${meta.shard} was stopped at its time limit`
        : `shard ${meta.shard} failed`,
    );
  return out;
}

/** Add one shard's files to what is gathered. */
function gather(into: Gathered, dir: string, name: string, head: string | undefined): void {
  const meta = metaOf(path.join(dir, name));
  if (!meta) {
    into.problems.push(`${name} is not the record of a shard`);
    return;
  }
  into.metas.push(meta);
  const base = path.join(dir, meta.shard);
  if (!existsSync(`${base}.json`) || !existsSync(`${base}.cover`)) {
    into.problems.push(`shard ${meta.shard} left no ${meta.shard}.json or no ${meta.shard}.cover`);
    return;
  }
  into.problems.push(...shardProblems(meta, head));
  const stream = readEvents(readFileSync(`${base}.json`, "utf8"));
  into.events.push(...stream.events);
  into.byShard.set(meta.shard, [...stream.events]);
  into.plain.push(...stream.plain);
  into.profiles.push(readFileSync(`${base}.cover`, "utf8"));
  const ran = packagesRun(stream.events);
  for (const part of meta.parts ?? []) {
    if (!ran.delete(part.package) && !into.parts.has(part.package)) continue;
    const seen = into.parts.get(part.package) ?? [];
    into.parts.set(part.package, [...seen, { ...part, shard: meta.shard }]);
  }
  for (const pkg of ran) {
    const other = into.owner.get(pkg);
    if (other !== undefined && other !== meta.shard)
      into.problems.push(`package ${pkg} ran in the shards ${other} and ${meta.shard}`);
    into.owner.set(pkg, meta.shard);
  }
}

/** What is wrong with the parts of a split package: its rest and each part cut out of it must have run once, cut alike. */
function partProblems(pkg: string, parts: readonly (ShardPart & { shard: string })[]): string[] {
  const out: string[] = [];
  const twice = (mode: string, of: readonly { shard: string }[]): void => {
    if (of.length > 1)
      out.push(
        `package ${pkg} ran its -${mode} part in the shards ${of.map((p) => p.shard).join(" and ")}`,
      );
  };
  const rests = parts.filter((p) => p.mode === "skip");
  const cuts = new Map<string, (ShardPart & { shard: string })[]>();
  for (const p of parts.filter((p) => p.mode === "run")) {
    const key = JSON.stringify([p.tests, p.before ?? ""]);
    cuts.set(key, [...(cuts.get(key) ?? []), p]);
  }
  for (const [mode, ran] of [
    ["run", cuts.size],
    ["skip", rests.length],
  ] as const)
    if (ran === 0) out.push(`package ${pkg} is split, and no shard ran its -${mode} part`);
  for (const of of cuts.values()) twice("run", of);
  twice("skip", rests);
  const runs = [...cuts.values()].map((of) => of[0] as ShardPart);
  if (runs.length > 0 && rests.length > 0 && !cutAlike(runs, rests))
    out.push(
      `package ${pkg} was split by different expressions, or a -run part of it did not run, so a test may not have run`,
    );
  return out;
}

/**
 * The `-run` parts make a chain, each skipping the expressions of those before it, and the rest skips them all: then each test of
 * the package ran in exactly one of these runs.
 */
function cutAlike(runs: readonly ShardPart[], rests: readonly ShardPart[]): boolean {
  let before = "";
  for (const run of [...runs].sort((a, b) => (a.before ?? "").length - (b.before ?? "").length)) {
    if ((run.before ?? "") !== before) return false;
    before = before === "" ? run.tests : `${before}|${run.tests}`;
  }
  return rests.every((rest) => rest.tests === before);
}

/** What is wrong with the split packages of the gathered results. */
function splitProblems(got: Gathered): string[] {
  return [...got.parts].flatMap(([pkg, parts]) => [
    ...(got.owner.has(pkg) ? [`package ${pkg} ran whole and in parts`] : []),
    ...partProblems(pkg, parts),
  ]);
}

/**
 * Read the results in `dir`. `expected` is every package of the module (`go list ./...`) when it is known: each must have
 * run in exactly one shard. `head` is the commit of the checkout: each shard must have run on it, when both are known.
 */
export function collectResults(
  dir: string,
  expected: readonly string[] | undefined,
  head: string | undefined,
): Collected {
  const names = existsSync(dir)
    ? readdirSync(dir)
        .filter((n) => n.endsWith(".meta.json"))
        .sort()
    : [];
  const got: Gathered = {
    metas: [],
    events: [],
    byShard: new Map(),
    plain: [],
    profiles: [],
    owner: new Map(),
    parts: new Map(),
    problems:
      names.length === 0
        ? [`no shard left its results in ${dir} (the files <shard>.meta.json)`]
        : [],
  };
  for (const name of names) gather(got, dir, name, head);
  got.problems.push(...splitProblems(got));
  const missing = (expected ?? []).filter((pkg) => !got.owner.has(pkg) && !got.parts.has(pkg));
  if (missing.length > 0)
    got.problems.push(
      `no shard has a result for ${missing.length} package(s): ${missing.slice(0, 10).join(", ")}${missing.length > 10 ? ", …" : ""}`,
    );
  return {
    metas: got.metas,
    events: got.events,
    byShard: got.byShard,
    plain: got.plain,
    profile: mergeProfiles(got.profiles),
    seconds: Math.max(0, ...got.metas.map((m) => m.seconds)),
    problems: got.problems,
  };
}
