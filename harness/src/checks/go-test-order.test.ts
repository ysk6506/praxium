/** The order `go test` starts the packages in: the units of `test_first` first, the tests those of `./...` (ADR-0151). */
import { describe, expect, test } from "vitest";
import { GO_ARCHITECTURE, goLines, goRepo } from "../test-support/go-repo";
import { run } from "./go-arch";
import { loadGoConfig } from "./go-config";
import { goTestPackages, runTests } from "./go-cover";

const ARCH = "harness/config/architecture.yaml";
const withFirst = (list: string): Record<string, string> => ({
  [ARCH]: `${GO_ARCHITECTURE}  test_first: ${list}\n`,
});
const configOf = (root: string) =>
  loadGoConfig(root) as NonNullable<ReturnType<typeof loadGoConfig>>;

describe("Go tests: the packages that start first [REQ-023]", () => {
  test("the units of test_first come first in their order, and ./... follows them", () => {
    expect(goTestPackages(configOf(goRepo()))).toEqual(["./..."]);
    const root = goRepo(withFirst("[core.model, cmd.app]"));
    expect(goTestPackages(configOf(root))).toEqual(["./internal/model", "./cmd/app", "./..."]);
  });

  test("a name of test_first that is no unit is GOARCH006 and is not given to go test", () => {
    const root = goRepo(withFirst("[core.ghost, core.model]"));
    expect(goTestPackages(configOf(root))).toEqual(["./internal/model", "./..."]);
    const found = run(root, configOf(root)).filter((v) => v.code === "GOARCH006");
    expect(found.map((v) => v.message)).toEqual([
      "test_first names 'core.ghost', which is not a Go unit",
    ]);
    const named = goRepo(withFirst("[core.model]"));
    expect(run(named, configOf(named))).toEqual([]);
  });

  test("the order changes nothing of what runs: the same coverage, and a failing test still fails the run", () => {
    const plain = goRepo();
    const first = goRepo(withFirst("[core.model, core.kernel]"));
    const before = runTests(plain, configOf(plain));
    const after = runTests(first, configOf(first));
    expect(after.violations).toEqual([]);
    const sorted = (units: typeof before.units) =>
      [...units].sort(([a], [b]) => a.localeCompare(b));
    expect(sorted(after.units)).toEqual(sorted(before.units));
    expect(after.units.size).toBe(2);
    const failing = goLines(
      "package kernel",
      'import "testing"',
      'func TestBreaks(t *testing.T) { t.Fatal("still run") }',
    );
    const broken = goRepo({
      ...withFirst("[core.model]"),
      "backend/internal/kernel/breaks_test.go": failing,
    });
    const result = runTests(broken, configOf(broken));
    expect(result.violations.map((v) => v.code)).toEqual(["GOTEST001"]);
    expect(result.violations[0]?.message).toContain("still run");
  });
});
