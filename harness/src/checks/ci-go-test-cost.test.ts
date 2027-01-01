import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, test } from "vitest";
import YAML from "yaml";
import { findRoot } from "../common";
import { PACKAGE_TIME_LIMIT_MS, SHARD_EARLY_LIMIT_MS } from "./go-cover";
import { TOOL_TIME_LIMIT_MS } from "./go-run";

const real = (file: string): string => readFileSync(path.join(findRoot(), file), "utf8");

type Step = { name?: string; run?: string };
type Job = { env?: Record<string, string>; steps: Step[] };
const testJob = (): Job =>
  (YAML.parse(real(".github/workflows/ci.yml")) as { jobs: { "go-test": Job } }).jobs["go-test"];

describe("what keeps the Go tests of the CI `go-test` shard jobs cheap (ADR-0249, ADR-0258) [REQ-023]", () => {
  test("the limits are the ones of ADR-0165 and ADR-0166, for each shard now: 900 s for a shard, 840 s for a package [REQ-1685]", () => {
    expect(TOOL_TIME_LIMIT_MS).toBe(900 * 1000);
    expect(PACKAGE_TIME_LIMIT_MS).toBe(840 * 1000);
  });

  test("a shard fails before it reaches its limit, at 630 s [REQ-1685]", () => {
    expect(SHARD_EARLY_LIMIT_MS).toBe(630 * 1000);
  });

  test("the job collects Go garbage at 4 times the live heap", () => {
    expect(testJob().env?.GOGC).toBe("400");
  });

  test("the release build is compiled once before the timed run, with the flags of scripts/release-build.sh", () => {
    const job = testJob();
    const warm = job.steps.findIndex((s) => s.name === "Warm the build cache of the release build");
    const timed = job.steps.findIndex((s) =>
      s.run?.includes("harness/src/checks/go-shards.ts run"),
    );
    expect(warm).toBeGreaterThanOrEqual(0);
    expect(timed).toBeGreaterThan(warm);
    const command = job.steps[warm]?.run ?? "";
    const script = real("scripts/release-build.sh");
    for (const flag of ["CGO_ENABLED=0", "-trimpath", "-buildvcs=false"]) {
      expect(command).toContain(flag);
      expect(script).toContain(flag);
    }
    expect(command).toContain("./cmd/praxium");
  });

  test("the throwaway PostgreSQL server runs without JIT", () => {
    expect(real("scripts/with-postgres.sh")).toContain("-c jit=off");
  });
});
