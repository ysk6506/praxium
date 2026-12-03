import path from "node:path";
import { describe, expect, test } from "vitest";
import { goRepo } from "../test-support/go-repo";
import { loadGoConfig } from "./go-config";
import { goTestArgs, goTestPackages, PACKAGE_TIME_LIMIT_MS } from "./go-cover";
import { runTool, TOOL_TIME_LIMIT_MS } from "./go-run";

describe("the time limit go test gives each package (ADR-0166) [REQ-023]", () => {
  test("is one minute under the harness's own limit and goes before the packages", () => {
    expect(PACKAGE_TIME_LIMIT_MS).toBe(TOOL_TIME_LIMIT_MS - 60 * 1000);
    const config = loadGoConfig(goRepo()) as NonNullable<ReturnType<typeof loadGoConfig>>;
    const args = goTestArgs(config, "/scratch/cover.out");
    expect(args.slice(0, 5)).toEqual([
      "test",
      "-count=1",
      "-json",
      `-timeout=${PACKAGE_TIME_LIMIT_MS / 1000}s`,
      "-coverprofile=/scratch/cover.out",
    ]);
    expect(args.slice(5)).toEqual(goTestPackages(config));
  });

  test("go test takes the arguments as they are and runs the tests", () => {
    const root = goRepo();
    const config = loadGoConfig(root) as NonNullable<ReturnType<typeof loadGoConfig>>;
    const profile = path.join(root, "cover.out");
    const result = runTool(path.join(root, config.root), "go", goTestArgs(config, profile));
    expect(result.missing).toBe(false);
    expect(result.ok).toBe(true);
    expect(result.stdout).toContain('"Action":"pass"');
  });
});
