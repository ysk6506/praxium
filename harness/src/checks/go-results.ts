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
 * package that no shard ran, a package two shards ran. A package that the plan does not know still runs, in the default
 * shard (go-shards.ts), and so it is found here like any other.
 */
import { existsSync, readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { readEvents, type TestEvent } from "./go-test-json";

/** The environment variable that names the folder of shard results. */
export const RESULTS_ENV = "PRAXIUM_GO_RESULTS";

/** What a shard writes next to its events and its profile. */
export interface ShardMeta {
  readonly shard: string;
  /** The commit the shard ran on; empty outside a git checkout. */
  readonly commit: string;
  /** The import paths the shard gave to `go test`. */
  readonly packages: readonly string[];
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
  for (const pkg of packagesRun(stream.events)) {
    const other = into.owner.get(pkg);
    if (other !== undefined && other !== meta.shard)
      into.problems.push(`package ${pkg} ran in the shards ${other} and ${meta.shard}`);
    into.owner.set(pkg, meta.shard);
  }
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
    problems:
      names.length === 0
        ? [`no shard left its results in ${dir} (the files <shard>.meta.json)`]
        : [],
  };
  for (const name of names) gather(got, dir, name, head);
  const missing = (expected ?? []).filter((pkg) => !got.owner.has(pkg));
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
