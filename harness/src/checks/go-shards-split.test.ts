import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { afterEach, describe, expect, test } from "vitest";
import { goLines, goRepo } from "../test-support/go-repo";
import { loadGoConfig } from "./go-config";
import { runTests } from "./go-cover";
import { collectResults, RESULTS_ENV } from "./go-results";
import { formatPlan, parsePlan, planTimes, replan, runShard, type ShardPlan } from "./go-shards";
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
