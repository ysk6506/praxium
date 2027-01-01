/**
 * A package split by the names of its tests into parts that run apart (ADR-0265, ADR-0267), as go-shards.ts plans and runs them.
 * The parts of a split are cut out in their order: each runs the tests its expression matches (`-run`) and none of those of the
 * parts before it (`-skip`), and the package's own shard runs what no expression matches. So every test runs exactly once, a new
 * one too, whether or not two expressions match it.
 */
import type { ShardPart } from "./go-results";

export interface PlanEntry {
  /** The shard that runs the package. */
  readonly shard: string;
  /** The time of the package in the measured run, in seconds. */
  readonly seconds: number;
}

/** A part of a package that runs apart from the rest of it: the tests whose name matches, in another run. */
export interface SplitEntry extends PlanEntry {
  /** The `-run` expression of the part; the parts after it and the rest of the package skip it. */
  readonly tests: string;
}

/** The splits of a plan by package: one part as it is, or a list of parts. */
export type Splits = Readonly<Record<string, SplitEntry | readonly SplitEntry[]>>;

/** One `go test` of a shard: whole packages, or one part of a split package. */
export interface ShardRun {
  readonly packages: readonly string[];
  readonly part?: Omit<ShardPart, "seconds">;
}

const partsOf = (entry: SplitEntry | readonly SplitEntry[] | undefined): readonly SplitEntry[] =>
  entry === undefined ? [] : Array.isArray(entry) ? entry : [entry as SplitEntry];

/** Every part of every split. */
export const splitEntries = (splits: Splits | undefined): SplitEntry[] =>
  Object.values(splits ?? {}).flatMap(partsOf);

/** The expression that matches what any of the expressions matches. */
const either = (parts: readonly SplitEntry[]): string => parts.map((p) => p.tests).join("|");

export const entryText = (e: PlanEntry): string =>
  `"shard": ${JSON.stringify(e.shard)}, "seconds": ${e.seconds}`;

/** A split as the plan file keeps it: a part on one line, in a list when there is more than the one. */
export function splitText(name: string, entry: SplitEntry | readonly SplitEntry[]): string {
  const line = (e: SplitEntry): string =>
    `{ "tests": ${JSON.stringify(e.tests)}, ${entryText(e)} }`;
  const text = Array.isArray(entry)
    ? `[\n${entry.map((e) => `      ${line(e)}`).join(",\n")}\n    ]`
    : line(entry as SplitEntry);
  return `    ${JSON.stringify(name)}: ${text}`;
}

/**
 * A split is refused when an expression of it has a `/`: `-run` and `-skip` then match the levels of subtests apart and no longer
 * cut the tests apart. A list with no part, or with one expression twice, is refused too. `what` names the split in the error.
 */
export function checkSplit(
  what: string,
  entry: SplitEntry | readonly SplitEntry[],
  shards: readonly string[],
): void {
  const parts = partsOf(entry);
  if (parts.length === 0) throw new Error(`${what} needs "tests" in at least one part`);
  if (new Set(parts.map((p) => p.tests)).size < parts.length)
    throw new Error(`${what} has the same "tests" twice`);
  for (const part of parts) {
    if (!shards.includes(part.shard))
      throw new Error(`${what} is in the shard ${part.shard}, which is not one of the shards`);
    if (typeof part.tests !== "string" || part.tests === "" || part.tests.includes("/"))
      throw new Error(`${what} needs "tests", an expression over test names with no "/"`);
    if (typeof part.seconds !== "number" || !(part.seconds >= 0))
      throw new Error(`${what} has no time in seconds`);
  }
}

/**
 * The runs of `shard` for the split packages: the parts it has, each alone, and then the rest of each split package among
 * `here`, the packages of the shard. `all` is every package of the module.
 */
export function runParts(
  splits: Splits | undefined,
  shard: string,
  all: readonly string[],
  here: readonly string[],
  module: string,
): ShardRun[] {
  const of = (pkg: string): readonly SplitEntry[] =>
    partsOf(splits?.[pkg.slice(module.length + 1)]);
  const cut = all.flatMap((pkg) =>
    of(pkg).flatMap((entry, i, parts) => {
      if (entry.shard !== shard) return [];
      const before = i > 0 ? { before: either(parts.slice(0, i)) } : {};
      const part = { package: pkg, mode: "run" as const, tests: entry.tests, ...before };
      return [{ packages: [pkg], part }];
    }),
  );
  const rests = here
    .filter((pkg) => of(pkg).length > 0)
    .map((pkg) => ({
      packages: [pkg],
      part: { package: pkg, mode: "skip" as const, tests: either(of(pkg)) },
    }));
  return [...cut, ...rests];
}

/** The arguments of `go test` that choose the tests of a part; none for whole packages. */
export function filterOf(part: ShardRun["part"]): string[] {
  if (!part) return [];
  return [`-${part.mode}`, part.tests, ...(part.before ? ["-skip", part.before] : [])];
}

/** The name the time of a part is kept under: the package, and for a part cut out after another also its expression. */
export const partKey = (name: string, part: Pick<ShardPart, "tests" | "before">): string =>
  part.before ? `${name} ${part.tests}` : name;

/** Each part of the splits as a unit to balance, with its time in the runs, or the one the plan has when the runs have none. */
export function splitUnits(
  splits: Splits | undefined,
  times: ReadonlyMap<string, number>,
): [string, number][] {
  return Object.entries(splits ?? {}).flatMap(([name, entry]) =>
    partsOf(entry).map((part, i): [string, number] => {
      const key = i === 0 ? name : `${name} ${part.tests}`;
      return [`${name}#${i}`, times.get(key) ?? part.seconds];
    }),
  );
}

/** The packages and the splits of a plan whose parts were balanced as the units of `splitUnits`. */
export function replanSplits(
  old: Splits,
  placed: Readonly<Record<string, PlanEntry>>,
): { packages: Record<string, PlanEntry>; splits: Splits } {
  const packages = Object.fromEntries(
    Object.entries(placed).filter(([name]) => !name.includes("#")),
  );
  const splits = Object.fromEntries(
    Object.entries(old).map(([name, entry]) => {
      const parts = partsOf(entry).map((part, i) => ({
        ...(placed[`${name}#${i}`] as PlanEntry),
        tests: part.tests,
      }));
      return [name, Array.isArray(entry) ? parts : (parts[0] as SplitEntry)];
    }),
  );
  return { packages, splits };
}
