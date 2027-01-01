import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { afterEach, describe, expect, test } from "vitest";
import { goLines, goRepo } from "../test-support/go-repo";
import { loadGoConfig } from "./go-config";
import { runTests } from "./go-cover";
import { collectResults, RESULTS_ENV } from "./go-results";
import {
  formatPlan,
  parsePlan,
  planTimes,
  replan,
  runShard,
  type ShardPlan,
  shardRuns,
} from "./go-shards";
import { readEvents } from "./go-test-json";

const MODEL = "example.test/app/internal/model";

/** A package with two tests, each of which alone covers one of its two functions. */
const FILES = {
  "backend/internal/model/halves.go": goLines(
    "package model",
    "func Left() int { return 1 }",
    "func Right() int { return 2 }",
  ),
  "backend/internal/model/halves_test.go": goLines(
    "package model",
    'import "testing"',
    'func TestMergeLeft(t *testing.T) { t.Run("sub", func(t *testing.T) { Left() }) }',
    "func TestRight(t *testing.T) { Right() }",
  ),
};

const split = (tests = "^TestMerge"): ShardPlan => ({
  shards: ["s1", "s2"],
  default: "s1",
  packages: {
    "internal/kernel": { shard: "s1", seconds: 1 },
    "internal/model": { shard: "s2", seconds: 4 },
  },
  splits: { "internal/model": { shard: "s1", seconds: 3, tests } },
});

describe("a package split across shards by the names of its tests (ADR-0265) [REQ-2021]", () => {
  const dirs: string[] = [];
  afterEach(() => {
    for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true });
    delete process.env[RESULTS_ENV];
  });
  const scratch = (): string => {
    const d = mkdtempSync(path.join(tmpdir(), "split-"));
    dirs.push(d);
    return d;
  };
  const setup = () => {
    const root = goRepo(FILES);
    const config = loadGoConfig(root) as NonNullable<ReturnType<typeof loadGoConfig>>;
    return { root, config, out: scratch() };
  };
  const ranIn = (out: string, shard: string): string[] =>
    readEvents(readFileSync(path.join(out, `${shard}.json`), "utf8"))
      .events.filter((e) => e.Package === MODEL && e.Action === "pass" && e.Test)
      .map((e) => e.Test as string)
      .sort();

  test("each test runs exactly once, and the merged coverage is that of one run of everything", () => {
    const { root, config, out } = setup();
    for (const shard of ["s1", "s2"]) expect(runShard(root, config, split(), shard, out)).toBe(0);
    expect(ranIn(out, "s1")).toEqual(["TestMergeLeft", "TestMergeLeft/sub"]);
    expect(ranIn(out, "s2")).toEqual(["TestDouble", "TestRight"]);
    const whole = runTests(root, config);
    process.env[RESULTS_ENV] = out;
    const merged = runTests(root, config);
    expect(merged.violations).toEqual([]);
    const byName = (m: typeof whole.units) => [...m].sort(([a], [b]) => (a < b ? -1 : 1));
    expect(byName(merged.units)).toEqual(byName(whole.units));
  });

  test("a part that did not run, ran twice or was cut by another expression is never a pass", () => {
    const { root, config, out } = setup();
    expect(runShard(root, config, split(), "s1", out)).toBe(0);
    expect(collectResults(out, [MODEL], undefined).problems.join()).toContain(
      "no shard ran its -skip part",
    );
    expect(runShard(root, config, split("^TestOther"), "s2", out)).toBe(0);
    expect(collectResults(out, [MODEL], undefined).problems.join()).toContain(
      "split by different expressions",
    );
    expect(runShard(root, config, split(), "s2", out)).toBe(0);
    expect(collectResults(out, [MODEL], undefined).problems).toEqual([]);
    const record = readFileSync(path.join(out, "s1.meta.json"), "utf8");
    writeFileSync(path.join(out, "s3.meta.json"), record.replace('"s1"', '"s3"'));
    for (const end of ["json", "cover"])
      writeFileSync(path.join(out, `s3.${end}`), readFileSync(path.join(out, `s1.${end}`)));
    expect(collectResults(out, [MODEL], undefined).problems.join()).toContain(
      "ran its -run part in the shards s1 and s3",
    );
  });

  test("the plan keeps the split, and a plan made anew from the runs balances each part", () => {
    const { root, config, out } = setup();
    for (const shard of ["s1", "s2"]) runShard(root, config, split(), shard, out);
    const files = ["s1", "s2"].map((s) => path.join(out, `${s}.json`));
    const times = planTimes(files, config.module, split().splits ?? {});
    expect([...times.parts.keys()]).toEqual(["internal/model"]);
    expect(times.packages.has("internal/model")).toBe(true);
    const made = replan(
      split(),
      new Map([["internal/model", 50]]),
      new Map([["internal/model", 60]]),
      ["s1", "s2"],
    );
    expect(made.splits?.["internal/model"]).toEqual({
      shard: "s1",
      seconds: 60,
      tests: "^TestMerge",
    });
    expect(made.packages["internal/model"]).toEqual({ shard: "s2", seconds: 50 });
    expect(parsePlan(formatPlan(made))).toEqual(made);
  });

  test("an expression that cannot cut the tests in two is refused", () => {
    for (const tests of ["", "TestMerge/sub"])
      expect(() => parsePlan(JSON.stringify(split(tests)))).toThrow(/tests/);
    expect(() => parsePlan(JSON.stringify({ ...split(), packages: {} }))).toThrow(/packages/);
  });
});

/** A package with three tests, each of which alone covers one of its three functions. */
const THIRDS = {
  "backend/internal/model/thirds.go": goLines(
    "package model",
    "func Left() int { return 1 }",
    "func Middle() int { return 2 }",
    "func Right() int { return 3 }",
  ),
  "backend/internal/model/thirds_test.go": goLines(
    "package model",
    'import "testing"',
    'func TestMergeLeft(t *testing.T) { t.Run("sub", func(t *testing.T) { Left() }) }',
    "func TestMergeMiddle(t *testing.T) { Middle() }",
    "func TestRight(t *testing.T) { Right() }",
  ),
};

/** Two parts cut out of the package and its rest; the second expression also matches what the first does. */
const thirds = (): ShardPlan => ({
  shards: ["s1", "s2", "s3"],
  default: "s1",
  packages: {
    "internal/kernel": { shard: "s1", seconds: 1 },
    "internal/model": { shard: "s3", seconds: 4 },
  },
  splits: {
    "internal/model": [
      { shard: "s1", seconds: 3, tests: "^TestMergeL" },
      { shard: "s2", seconds: 2, tests: "^TestMerge" },
    ],
  },
});

describe("a package split into three or more parts by the names of its tests (ADR-0267) [REQ-2021]", () => {
  const dirs: string[] = [];
  afterEach(() => {
    for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true });
    delete process.env[RESULTS_ENV];
  });
  const setup = () => {
    const root = goRepo(THIRDS);
    const config = loadGoConfig(root) as NonNullable<ReturnType<typeof loadGoConfig>>;
    const out = mkdtempSync(path.join(tmpdir(), "parts-"));
    dirs.push(out);
    return { root, config, out };
  };
  const ranIn = (out: string, shard: string): string[] =>
    readEvents(readFileSync(path.join(out, `${shard}.json`), "utf8"))
      .events.filter((e) => e.Package === MODEL && e.Action === "pass" && e.Test)
      .map((e) => e.Test as string)
      .sort();
  const problems = (out: string): string => collectResults(out, [MODEL], undefined).problems.join();

  test("each test runs exactly once, also one that two expressions match, and the coverage is whole", () => {
    const { root, config, out } = setup();
    for (const shard of thirds().shards)
      expect(runShard(root, config, thirds(), shard, out)).toBe(0);
    expect(ranIn(out, "s1")).toEqual(["TestMergeLeft", "TestMergeLeft/sub"]);
    expect(ranIn(out, "s2")).toEqual(["TestMergeMiddle"]);
    expect(ranIn(out, "s3")).toEqual(["TestDouble", "TestRight"]);
    const whole = runTests(root, config);
    process.env[RESULTS_ENV] = out;
    const merged = runTests(root, config);
    expect(merged.violations).toEqual([]);
    const byName = (m: typeof whole.units) => [...m].sort(([a], [b]) => (a < b ? -1 : 1));
    expect(byName(merged.units)).toEqual(byName(whole.units));
  });

  test("a part that did not run, ran twice or was cut in another order is never a pass", () => {
    const { root, config, out } = setup();
    for (const shard of ["s1", "s3"]) runShard(root, config, thirds(), shard, out);
    expect(problems(out)).toContain("a -run part of it did not run");
    runShard(root, config, thirds(), "s2", out);
    expect(problems(out)).toBe("");
    const turned = thirds();
    const parts = turned.splits?.["internal/model"] as readonly object[];
    const reversed = { ...turned, splits: { "internal/model": [...parts].reverse() } };
    runShard(root, config, reversed as ShardPlan, "s2", out);
    expect(problems(out)).toContain("split by different expressions");
    runShard(root, config, thirds(), "s2", out);
    const record = readFileSync(path.join(out, "s2.meta.json"), "utf8");
    writeFileSync(path.join(out, "s4.meta.json"), record.replace('"s2"', '"s4"'));
    for (const end of ["json", "cover"])
      writeFileSync(path.join(out, `s4.${end}`), readFileSync(path.join(out, `s2.${end}`)));
    expect(problems(out)).toContain("ran its -run part in the shards s2 and s4");
  });

  test("the plan keeps the list of parts, and a plan made anew balances each part by its own time", () => {
    const { root, config, out } = setup();
    for (const shard of thirds().shards) runShard(root, config, thirds(), shard, out);
    const files = thirds().shards.map((s) => path.join(out, `${s}.json`));
    const times = planTimes(files, config.module, thirds().splits ?? {});
    expect([...times.parts.keys()].sort()).toEqual(["internal/model", "internal/model ^TestMerge"]);
    const made = replan(
      thirds(),
      new Map([["internal/model", 50]]),
      new Map([
        ["internal/model", 70],
        ["internal/model ^TestMerge", 60],
      ]),
      ["s1", "s2", "s3"],
    );
    expect(made.splits?.["internal/model"]).toEqual([
      { shard: "s1", seconds: 70, tests: "^TestMergeL" },
      { shard: "s2", seconds: 60, tests: "^TestMerge" },
    ]);
    expect(made.packages["internal/model"]).toEqual({ shard: "s3", seconds: 50 });
    expect(parsePlan(formatPlan(made))).toEqual(made);
  });

  test("two parts may share a shard, and a list that does not cut the tests apart is refused", () => {
    const plan = thirds();
    const together = {
      ...plan,
      splits: {
        "internal/model": [
          { shard: "s2", seconds: 3, tests: "^TestA" },
          { shard: "s2", seconds: 2, tests: "^TestB" },
        ],
      },
    };
    const module = "example.test/app";
    const runs = shardRuns(parsePlan(JSON.stringify(together)), "s2", [MODEL], module);
    expect(runs.map((r) => [r.part?.tests, r.part?.before])).toEqual([
      ["^TestA", undefined],
      ["^TestB", "^TestA"],
    ]);
    const one = { shard: "s1", seconds: 1, tests: "^TestA" };
    for (const list of [[], [one, one], [one, { ...one, tests: "^TestB/sub" }]])
      expect(() =>
        parsePlan(JSON.stringify({ ...plan, splits: { "internal/model": list } })),
      ).toThrow(/tests/);
  });
});
