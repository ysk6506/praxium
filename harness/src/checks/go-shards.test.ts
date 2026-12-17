import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { afterEach, describe, expect, test } from "vitest";
import YAML from "yaml";
import { findRoot } from "../common";
import { goLines, goRepo } from "../test-support/go-repo";
import { loadGoConfig } from "./go-config";
import { runTests, SHARD_EARLY_LIMIT_MS } from "./go-cover";
import { collectResults, mergeProfiles, RESULTS_ENV } from "./go-results";
import { TOOL_TIME_LIMIT_MS } from "./go-run";
import {
  balance,
  formatPlan,
  loadPlan,
  loads,
  parsePlan,
  planPath,
  runShard,
  type ShardPlan,
  shardPackages,
  timings,
} from "./go-shards";
import { readEvents } from "./go-test-json";

const MODULE = "example.test/app";
const ALL = ["kernel", "model", "other", "app"].map((n) => `${MODULE}/internal/${n}`);

const plan = (packages: ShardPlan["packages"], def = "s2"): ShardPlan => ({
  shards: ["s1", "s2"],
  default: def,
  packages,
});

describe("the Go tests in shards: which package runs where (ADR-0258) [REQ-023] [REQ-1941]", () => {
  test("a package of the plan runs in its shard only, and one the plan does not name runs in the default shard", () => {
    const p = plan({
      "internal/kernel": { shard: "s1", seconds: 5 },
      "internal/model": { shard: "s2", seconds: 9 },
    });
    expect(shardPackages(p, "s1", ALL, MODULE)).toEqual([`${MODULE}/internal/kernel`]);
    expect(shardPackages(p, "s2", ALL, MODULE)).toEqual([
      `${MODULE}/internal/app`,
      `${MODULE}/internal/other`,
      `${MODULE}/internal/model`,
    ]);
  });

  test("every package runs in exactly one shard, whatever the plan names", () => {
    const p = plan({
      "internal/kernel": { shard: "s1", seconds: 5 },
      "internal/gone": { shard: "s1", seconds: 1 },
    });
    const ran = ["s1", "s2"].flatMap((s) => shardPackages(p, s, ALL, MODULE));
    expect([...ran].sort()).toEqual([...ALL].sort());
  });

  test("balancing puts the longest first into the lightest shard, and the lightest shard is the default", () => {
    const times = new Map([
      ["a", 100],
      ["b", 60],
      ["c", 50],
      ["d", 40],
      ["e", 10],
    ]);
    const p = balance(times, ["s1", "s2"]);
    expect(Object.fromEntries(Object.entries(p.packages).map(([k, v]) => [k, v.shard]))).toEqual({
      a: "s1",
      b: "s2",
      c: "s2",
      d: "s1",
      e: "s2",
    });
    expect([...loads(p)]).toEqual([
      ["s1", 140],
      ["s2", 120],
    ]);
    expect(p.default).toBe("s2");
  });

  test("the times of a plan come from the package events of `go test -json`", () => {
    const text = [
      { Action: "pass", Package: `${MODULE}/internal/kernel`, Elapsed: 1.5 },
      { Action: "pass", Package: `${MODULE}/internal/kernel`, Test: "TestX", Elapsed: 9 },
      { Action: "fail", Package: `${MODULE}/internal/model`, Elapsed: 2 },
      { Action: "skip", Package: `${MODULE}/internal/other` },
    ]
      .map((e) => JSON.stringify(e))
      .join("\n");
    expect([...timings(readEvents(text).events, MODULE)]).toEqual([
      ["internal/kernel", 1.5],
      ["internal/model", 2],
    ]);
  });

  test("a plan that names a shard it does not have, or a default that is not one, is refused", () => {
    expect(() =>
      parsePlan(JSON.stringify({ shards: ["s1"], default: "s2", packages: {} })),
    ).toThrow(/default/);
    expect(() =>
      parsePlan(
        JSON.stringify({
          shards: ["s1"],
          default: "s1",
          packages: { x: { shard: "s9", seconds: 1 } },
        }),
      ),
    ).toThrow(/s9/);
  });
});

describe("the checked-in plan of this repository (ADR-0258) [REQ-023] [REQ-1941]", () => {
  const root = findRoot();
  const config = loadGoConfig(root);
  const checked = loadPlan(root, config as NonNullable<typeof config>);

  test("the file is what the command writes, so regenerating it changes nothing but the times", () => {
    expect(formatPlan(checked)).toBe(
      readFileSync(planPath(root, config as NonNullable<typeof config>), "utf8"),
    );
  });

  test("every package of the plan still exists, so a removed package makes the plan be regenerated", () => {
    for (const name of Object.keys(checked.packages))
      expect(
        existsSync(path.join(root, "backend", name)),
        `${name} is gone: regenerate backend/ci-shards.json`,
      ).toBe(true);
  });

  test("the matrix of the CI job comes from the plan, and the job writes and reads what the merge reads", () => {
    const ci = YAML.parse(readFileSync(path.join(root, ".github/workflows/ci.yml"), "utf8")) as {
      jobs: Record<
        string,
        { strategy?: { matrix?: { shard?: string } }; needs?: string | string[] }
      >;
    };
    expect(ci.jobs["go-test"]?.strategy?.matrix?.shard).toBe(
      "${{ fromJSON(needs.changes.outputs.shards) }}",
    );
    const gate = ci.jobs.gate?.needs as string[];
    for (const job of ["go-test", "test"]) expect(gate).toContain(job);
    expect(checked.shards.length).toBeGreaterThan(1);
  });
});

describe("the Go tests of shards read back as one run (ADR-0258) [REQ-023] [REQ-1941]", () => {
  const dirs: string[] = [];
  afterEach(() => {
    for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true });
    delete process.env[RESULTS_ENV];
  });
  const scratch = (): string => {
    const d = mkdtempSync(path.join(tmpdir(), "shards-"));
    dirs.push(d);
    return d;
  };
  const configOf = (root: string) =>
    loadGoConfig(root) as NonNullable<ReturnType<typeof loadGoConfig>>;
  const split = (root: string): ShardPlan =>
    plan({
      "internal/kernel": { shard: "s1", seconds: 1 },
      "internal/model": { shard: "s2", seconds: 1 },
    });

  test("two shards give the coverage of one run of everything, and a package the plan does not name still runs", () => {
    const root = goRepo();
    const config = configOf(root);
    const out = scratch();
    for (const shard of ["s1", "s2"])
      expect(runShard(root, config, split(root), shard, out)).toBe(0);
    expect(JSON.parse(readFileSync(path.join(out, "s2.meta.json"), "utf8")).packages).toContain(
      `${MODULE}/cmd/app`,
    );
    const whole = runTests(root, config);
    process.env[RESULTS_ENV] = out;
    const merged = runTests(root, config);
    expect(merged.violations).toEqual([]);
    const byName = (m: typeof whole.units) => [...m].sort(([a], [b]) => (a < b ? -1 : 1));
    expect(byName(merged.units)).toEqual(byName(whole.units));
    expect(merged.notes.join("\n")).toContain("GOTEST007");
  });

  test("a shard that is missing is GOTEST001: a package that no shard ran is never a pass", () => {
    const root = goRepo();
    const config = configOf(root);
    const out = scratch();
    expect(runShard(root, config, split(root), "s1", out)).toBe(0);
    process.env[RESULTS_ENV] = out;
    const { violations } = runTests(root, config);
    expect(violations.map((v) => v.code)).toEqual(["GOTEST001"]);
    expect(violations[0]?.message).toContain("no shard has a result for");
  });

  test("a failed shard is GOTEST001 with what failed, and an empty folder is one too", () => {
    const failing = goLines(
      "package model",
      'import "testing"',
      "func TestFails(t *testing.T) {",
      '\tt.Fatal("the expectation broke")',
      "}",
    );
    const root = goRepo({ "backend/internal/model/broken_test.go": failing });
    const config = configOf(root);
    const out = scratch();
    expect(runShard(root, config, split(root), "s1", out)).toBe(0);
    expect(runShard(root, config, split(root), "s2", out)).toBe(1);
    process.env[RESULTS_ENV] = out;
    const failed = runTests(root, config).violations;
    expect(failed.map((v) => v.code)).toEqual(["GOTEST001"]);
    expect(failed[0]?.message).toContain("the expectation broke");
    process.env[RESULTS_ENV] = scratch();
    expect(runTests(root, config).violations[0]?.message).toContain("no shard left its results");
  });

  test("a shard that ran the Go tests for more than 70% of the limit is GOTEST008, with where its time went and the way out", () => {
    const root = goRepo();
    const config = configOf(root);
    const out = scratch();
    for (const shard of ["s1", "s2"])
      expect(runShard(root, config, split(root), shard, out)).toBe(0);
    const setSeconds = (shard: string, seconds: number): void => {
      const file = path.join(out, `${shard}.meta.json`);
      writeFileSync(file, JSON.stringify({ ...JSON.parse(readFileSync(file, "utf8")), seconds }));
    };
    process.env[RESULTS_ENV] = out;
    setSeconds("s1", 630);
    expect(runTests(root, config).violations).toEqual([]);
    setSeconds("s1", 631);
    const slow = runTests(root, config);
    expect(slow.violations.map((v) => v.code)).toEqual(["GOTEST008"]);
    expect(slow.violations[0]?.message).toContain(
      "shard s1 ran the Go tests for 631 s, over 630 s",
    );
    expect(slow.violations[0]?.message).toContain("internal/kernel");
    expect(slow.violations[0]?.fix).toContain("go-shards.ts plan");
    expect([...slow.units.keys()].sort()).toEqual(["core.kernel", "core.model"]);
    setSeconds("s2", 900);
    expect(runTests(root, config).violations.map((v) => v.message.slice(0, 8))).toEqual([
      "shard s1",
      "shard s2",
    ]);
  });

  test("the early limit of a shard is 70% of the limit of a run", () => {
    expect(SHARD_EARLY_LIMIT_MS).toBe(630 * 1000);
    expect(SHARD_EARLY_LIMIT_MS / TOOL_TIME_LIMIT_MS).toBeCloseTo(0.7, 10);
  });

  test("a shard of another commit is not trusted", () => {
    const out = scratch();
    mkdirSync(out, { recursive: true });
    const meta = {
      shard: "s1",
      commit: "a".repeat(40),
      packages: [],
      seconds: 1,
      ok: true,
      timedOut: false,
    };
    writeFileSync(path.join(out, "s1.meta.json"), JSON.stringify(meta));
    writeFileSync(path.join(out, "s1.json"), "");
    writeFileSync(path.join(out, "s1.cover"), "mode: set\n");
    expect(collectResults(out, [], "b".repeat(40)).problems.join()).toContain(
      "but the checkout is",
    );
  });

  test("merged profiles count a block once, add its hits and keep the first mode", () => {
    const a = "mode: set\nx.go:1.1,2.2 3 0\ny.go:1.1,2.2 2 1\n";
    const b = "mode: set\nx.go:1.1,2.2 3 4\nz.go:1.1,2.2 1 0\n";
    expect(mergeProfiles([a, b])).toBe(
      "mode: set\nx.go:1.1,2.2 3 4\ny.go:1.1,2.2 2 1\nz.go:1.1,2.2 1 0\n",
    );
  });
});
