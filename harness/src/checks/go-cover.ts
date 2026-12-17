/**
 * Go tests and their coverage (REQ-023, ADR-0019). `go test` runs once with a coverage profile; coverage is
 * measured per unit, as statements, from the tests of the unit's own package.
 *
 * The units named by `test_first` start first (ADR-0151); the tests that run are those of `./...`. The run is read as
 * `go test -json` events, so the time of every package and test is known even when the run is stopped (ADR-0158).
 *
 * GOTEST001 `go test` failed (a test or the build)
 * GOTEST002 a unit has Go code but no test
 * GOTEST007 a note, not a failure: the time of the run, the slowest packages and tests (go-test-json.ts)
 *
 * In the CI the tests are run by shard jobs, and this check reads their results instead of running `go test` (ADR-0258):
 * with the environment variable PRAXIUM_GO_RESULTS naming a folder of shard results (go-results.ts), `runTests` reads and
 * merges them and gives the same result, the same violations and the same notes as a run of its own would.
 * The floors and their ratchet live in coverage.ts (GOCOV001, GOCOV002, and COV003 for a lowered floor).
 */
import { readFileSync } from "node:fs";
import path from "node:path";
import { git, type Violation, violation } from "../common";
import { openScratch } from "../scratch";
import { type GoConfig, goFiles, unitOfPath } from "./go-config";
import { funcsOf } from "./go-lex";
import { collectResults, RESULTS_ENV } from "./go-results";
import {
  FAILURE_LINE_LIMIT,
  failureLines,
  type GoResult,
  runTool,
  TOOL_TIME_LIMIT_MS,
} from "./go-run";
import {
  outputText,
  readEvents,
  type TestStream,
  timesNote,
  unfinishedLines,
} from "./go-test-json";

export interface UnitCoverage {
  readonly percent: number;
  /** Statements measured: how much evidence the percentage rests on. */
  readonly measured: number;
}

const BLOCK = /^(.+?):\d+\.\d+,\d+\.\d+ (\d+) (\d+)$/;

/** Statements and covered statements per file of a coverage profile (paths as Go writes them). */
export function parseProfile(text: string): Map<string, [statements: number, covered: number]> {
  const files = new Map<string, [number, number]>();
  for (const line of text.split("\n")) {
    const match = BLOCK.exec(line);
    if (!match) continue;
    const entry = files.get(match[1] as string) ?? [0, 0];
    entry[0] += Number(match[2]);
    if (Number(match[3]) > 0) entry[1] += Number(match[2]);
    files.set(match[1] as string, entry);
  }
  return files;
}

/** Coverage per unit from a profile; files outside every unit are ignored. */
export function unitCoverage(config: GoConfig, profile: string): Map<string, UnitCoverage> {
  const totals = new Map<string, [number, number]>();
  for (const [file, [statements, covered]] of parseProfile(profile)) {
    const prefix = `${config.module}/`;
    const repoPath = file.startsWith(prefix) ? `${config.root}/${file.slice(prefix.length)}` : file;
    const unit = unitOfPath(config, repoPath);
    if (!unit) continue;
    const bucket = totals.get(unit.name) ?? [0, 0];
    bucket[0] += statements;
    bucket[1] += covered;
    totals.set(unit.name, bucket);
  }
  return new Map(
    [...totals]
      .filter(([, [all]]) => all > 0)
      .map(([name, [all, hit]]) => [name, { percent: (100 * hit) / all, measured: all }]),
  );
}

export interface GoTestRun {
  readonly violations: Violation[];
  readonly units: Map<string, UnitCoverage>;
  /** The GOTEST007 note of a run that happened, passed or failed; empty when Go is not installed (ADR-0158). */
  readonly notes: string[];
}

/**
 * The time limit `go test` gives each package: one minute under the harness's own limit (ADR-0166), so a package that
 * hangs or runs long stops itself first and its panic names the tests that were running, and the long packages of a
 * slow CI runner are held to the same limit as the whole run (ADR-0165) instead of Go's default of ten minutes.
 */
export const PACKAGE_TIME_LIMIT_MS = TOOL_TIME_LIMIT_MS - 60 * 1000;

/** The arguments of the one `go test` run: once, as JSON events, with the coverage profile, the package time limit. */
export function goTestArgs(config: GoConfig, profile: string): string[] {
  return [
    "test",
    "-count=1",
    "-json",
    `-timeout=${PACKAGE_TIME_LIMIT_MS / 1000}s`,
    `-coverprofile=${profile}`,
    ...goTestPackages(config),
  ];
}

/**
 * The packages `go test` is given: the units of `test_first` in their order, then `./...` (ADR-0151). `go test` starts
 * the packages in the order of its arguments and runs a package that two arguments name once, so the set of tests is the
 * set of `./...` and only the order they start in changes. A name that is not a unit is left out here (GOARCH006 reports
 * it).
 */
export function goTestPackages(config: GoConfig): string[] {
  const first = config.testFirst.flatMap((name) => {
    const unit = config.units.find((u) => u.name === name);
    if (!unit) return [];
    const rel = path.posix.relative(config.root, unit.path);
    return rel === "" || rel.startsWith("..") ? [] : [`./${rel}`];
  });
  return [...first, "./..."];
}

/** The import paths of the packages `go test` is given by name, in that order: the ones it prints first. */
function namedImports(config: GoConfig): string[] {
  return goTestPackages(config)
    .filter((arg) => arg !== "./...")
    .map((arg) => `${config.module}/${arg.slice(2)}`);
}

/**
 * The GOTEST001 message (ADR-0147, ADR-0158). The output `failureLines` reads is the text `go test` prints without
 * `-json`, rebuilt from the events, then standard error. A run stopped at its time limit first names the packages
 * and tests that had started and not finished, with the time since each started (`endedAt`, milliseconds).
 */
export function testFailureMessage(
  config: GoConfig,
  result: GoResult,
  stream: TestStream,
  endedAt: number,
): string {
  const text = outputText(stream, namedImports(config));
  const stopped: string[] = [];
  if (result.timedOut) {
    const open = unfinishedLines(stream.events, endedAt, config.module, FAILURE_LINE_LIMIT);
    stopped.push(
      `go test was stopped at its time limit of ${TOOL_TIME_LIMIT_MS / 1000} s; started and not finished, with the time since each started:`,
      ...(open.length > 0 ? open : ["(no package had started)"]),
    );
  }
  return ["go test failed:", ...stopped, failureLines(`${text}\n${result.stderr}`)].join("\n");
}

/**
 * Run every Go test once and read the coverage profile. A failing test is GOTEST001 and yields no coverage; its
 * message names what failed (`failureLines`, ADR-0147). Passed or failed, the run leaves its GOTEST007 note.
 */
export function runTests(root: string, config: GoConfig): GoTestRun {
  const results = process.env[RESULTS_ENV];
  if (results) return runTestsFromResults(root, config, results);
  const cwd = path.join(root, config.root);
  const scratch = openScratch();
  try {
    const profile = path.join(scratch.dir, "cover.out");
    const started = performance.now();
    const result = runTool(cwd, "go", goTestArgs(config, profile));
    const endedAt = Date.now();
    if (result.missing) {
      return {
        violations: [
          violation(
            "GOTOOL000",
            config.root,
            0,
            "the Go toolchain is not installed",
            "Install Go (the version in go.mod) and put it on the PATH.",
          ),
        ],
        units: new Map(),
        notes: [],
      };
    }
    const stream = readEvents(result.stdout);
    const notes = [timesNote(stream.events, (performance.now() - started) / 1000, config.module)];
    if (!result.ok) {
      return {
        violations: [
          violation(
            "GOTEST001",
            config.root,
            0,
            testFailureMessage(config, result, stream, endedAt),
            "A failing test means the code is wrong, not the test: fix the code.",
          ),
        ],
        units: new Map(),
        notes,
      };
    }
    return { violations: [], units: unitCoverage(config, readFileSync(profile, "utf8")), notes };
  } finally {
    scratch.dispose();
  }
}

/** The import paths of every package of the module, or undefined when `go list` cannot say. */
function listPackages(root: string, config: GoConfig): string[] | undefined {
  const result = runTool(path.join(root, config.root), "go", ["list", "./..."]);
  if (!result.ok) return undefined;
  return result.stdout.split("\n").filter((line) => line.trim() !== "");
}

/**
 * The run of shard jobs, read from their results (ADR-0258). What is checked is what `runTests` checks of a run of its own: a
 * result that cannot be trusted or a failed shard is GOTEST001 with the failures the shards' events show, and a good one gives
 * the coverage of each unit from the merged profile and the GOTEST007 note of the slowest shard.
 */
export function runTestsFromResults(root: string, config: GoConfig, dir: string): GoTestRun {
  const head = git(root, "rev-parse", "--verify", "HEAD")?.trim();
  const found = collectResults(path.resolve(root, dir), listPackages(root, config), head);
  const stream = { events: found.events, plain: found.plain };
  const notes = [timesNote(found.events, found.seconds, config.module)];
  const shards = found.metas.map((m) => `${m.shard} ${Math.round(m.seconds)} s`).join(", ");
  if (shards)
    notes.push(`NOTE coverage [GOTEST007] 조각별 Go 테스트 시간(함께 돌았다): ${shards}.`);
  if (found.problems.length > 0) {
    const stopped = found.metas.some((m) => m.timedOut);
    const message = testFailureMessage(
      config,
      { ok: false, missing: false, timedOut: stopped, stdout: "", stderr: "" },
      stream,
      Date.now(),
    );
    return {
      violations: [
        violation(
          "GOTEST001",
          config.root,
          0,
          `the Go tests of the shards did not pass: ${found.problems.join("; ")}\n${message}`,
          "A failing test means the code is wrong, not the test: fix the code. A shard that left no result is a problem of the CI job.",
        ),
      ],
      units: new Map(),
      notes,
    };
  }
  return { violations: [], units: unitCoverage(config, found.profile), notes };
}

/** A unit whose code has functions needs a test file with at least one `Test` function in its own folder. */
export function checkPresence(root: string, config: GoConfig): Violation[] {
  const files = goFiles(root, config);
  const out: Violation[] = [];
  for (const unit of config.units) {
    const own = files.filter((f) => path.posix.dirname(f.path) === unit.path);
    const hasCode = own.some((f) => !f.isTest && funcsOf(f.code).length > 0);
    const hasTests = own.some(
      (f) =>
        f.isTest &&
        funcsOf(f.code).some((fn) => /^Test[A-Z0-9_]/.test(fn.name) || fn.name === "Test"),
    );
    if (hasCode && !hasTests) {
      out.push(
        violation(
          "GOTEST002",
          unit.path,
          0,
          `unit '${unit.name}' has code but no test`,
          "Add a *_test.go file with a table-driven Test function in the unit's folder.",
        ),
      );
    }
  }
  return out;
}
