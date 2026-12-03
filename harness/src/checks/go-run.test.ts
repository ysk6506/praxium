import { describe, expect, test } from "vitest";
import { goLines, goRepo } from "../test-support/go-repo";
import { commitAll } from "../test-support/mini-repo";
import { checkGoCoverage } from "./coverage";
import { loadGoConfig } from "./go-config";
import { runTests } from "./go-cover";
import {
  FAILURE_LINE_LIMIT,
  FAILURE_TAIL_LINES,
  FALLBACK_TAIL_LINES,
  failureLines,
  MESSAGE_LINE_CHARS,
  tail,
} from "./go-run";
import { coverageRecord } from "./quality-go";
import { loadTestsConfig } from "./testguard";

/** `ok` lines of packages that passed, as `go test ./...` prints them after the failures (alphabetical order). */
const passed = (count: number, from = 0): string[] =>
  Array.from(
    { length: count },
    (_, i) =>
      `ok  \texample.test/app/internal/p${String(from + i).padStart(4, "0")}\t0.120s\tcoverage: 91.0% of statements`,
  );
const text = (...rows: string[]): string => rows.join("\n");

/** A failed test with a failed subtest and a reason over two lines, as Go 1.27 prints it without -v. */
const FAILED_TEST = [
  "--- FAIL: TestOuter (0.00s)",
  "    --- FAIL: TestOuter/inner (0.00s)",
  "        outer_test.go:6: want 3",
  "            got 4",
  "FAIL",
  "FAIL\texample.test/app/internal/alpha\t0.005s",
];

describe("go test failures in the message: what is picked [REQ-023]", () => {
  test("failures before hundreds of passing packages come first, the last lines follow", () => {
    const output = text(...passed(3), ...FAILED_TEST, ...passed(400, 3));
    const message = failureLines(output);
    const lines = message.split("\n");
    expect(lines.slice(0, 5)).toEqual([
      "--- FAIL: TestOuter (0.00s)",
      "    --- FAIL: TestOuter/inner (0.00s)",
      "        outer_test.go:6: want 3",
      "            got 4",
      "FAIL\texample.test/app/internal/alpha\t0.005s",
    ]);
    expect(lines[5]).toBe("last lines of the output:");
    expect(lines.slice(6)).toEqual(passed(400, 3).slice(-FAILURE_TAIL_LINES));
    expect(message).not.toContain("internal/p0000");
    // What the message said before ADR-0147: only passing packages, no name of what failed.
    expect(tail(output, 15)).not.toContain("FAIL");
  });

  test("a time-out names the tests that were running and leaves the goroutine stacks out", () => {
    const output = text(
      "panic: test timed out after 10m0s",
      "\trunning tests:",
      "\t\tTestSlowImport (9m59s)",
      "\t\tTestSlowImport/big (9m58s)",
      "",
      "goroutine 17 [running]:",
      "testing.(*M).startAlarm.func1()",
      "\t/usr/local/go/src/testing/testing.go:2961 +0x34a",
      "created by time.goFunc",
      "\t/usr/local/go/src/time/sleep.go:182 +0x2d",
      "FAIL\texample.test/app/internal/beta\t600.012s",
      ...passed(200),
    );
    const lines = failureLines(output).split("\n");
    expect(lines.slice(0, 5)).toEqual([
      "panic: test timed out after 10m0s",
      "\trunning tests:",
      "\t\tTestSlowImport (9m59s)",
      "\t\tTestSlowImport/big (9m58s)",
      "FAIL\texample.test/app/internal/beta\t600.012s",
    ]);
    expect(lines.join("\n")).not.toContain("goroutine");
  });

  test("a panic in a test keeps the failed test and the panic, not the stack", () => {
    const output = text(
      "--- FAIL: TestPanics (0.00s)",
      "panic: assignment to entry in nil map [recovered, repanicked]",
      "",
      "goroutine 22 [running]:",
      "testing.tRunner.func1.2({0x6b8600, 0x6eff10})",
      "\t/usr/local/go/src/testing/testing.go:2125 +0x232",
      "FAIL\texample.test/app/internal/gamma\t0.005s",
    );
    expect(failureLines(output).split("\n").slice(0, 3)).toEqual([
      "--- FAIL: TestPanics (0.00s)",
      "panic: assignment to entry in nil map [recovered, repanicked]",
      "FAIL\texample.test/app/internal/gamma\t0.005s",
    ]);
  });

  test("a package that does not build keeps its errors, up to the next package", () => {
    // stdout first, then stderr, as runTests joins them.
    const output = text(
      "FAIL\texample.test/app/internal/delta [build failed]",
      "ok  \texample.test/app/internal/echo\t0.003s",
      "FAIL",
      "# example.test/app/internal/delta",
      'internal/delta/delta.go:2:23: cannot use "x" (untyped string constant) as int value in return statement',
      "internal/delta/delta.go:5:2: undefined: missing",
      "# example.test/app/internal/zeta [example.test/app/internal/zeta.test]",
      "internal/zeta/zeta_test.go:9:4: not enough arguments in call to Run",
      "\thave ()",
      "\twant (int)",
    );
    expect(failureLines(output).split("\n").slice(0, 7)).toEqual([
      "FAIL\texample.test/app/internal/delta [build failed]",
      "# example.test/app/internal/delta",
      'internal/delta/delta.go:2:23: cannot use "x" (untyped string constant) as int value in return statement',
      "internal/delta/delta.go:5:2: undefined: missing",
      "# example.test/app/internal/zeta [example.test/app/internal/zeta.test]",
      "internal/zeta/zeta_test.go:9:4: not enough arguments in call to Run",
      "\thave ()",
    ]);
  });

  test("output a test prints outside its failure, and passing lines, are not failure lines", () => {
    const output = text(
      "debug: printed by a test to stdout",
      "--- FAIL: TestOne (0.01s)",
      "    one_test.go:3: broke",
      "debug: printed after the failure",
      "?   \texample.test/app/internal/notests\t[no test files]",
      "FAIL\texample.test/app/internal/one\t0.011s",
    );
    expect(failureLines(output).split("\n").slice(0, 4)).toEqual([
      "--- FAIL: TestOne (0.01s)",
      "    one_test.go:3: broke",
      "FAIL\texample.test/app/internal/one\t0.011s",
      "last lines of the output:",
    ]);
  });

  test("Windows line ends read like Unix ones", () => {
    const output = `${FAILED_TEST.join("\r\n")}\r\n`;
    expect(failureLines(output)).toBe(failureLines(`${FAILED_TEST.join("\n")}\n`));
    expect(failureLines(output)).not.toContain("\r");
  });
});

describe("go test failures in the message: the bounds [REQ-023]", () => {
  test("without any failure line the message is the last lines, as before", () => {
    const output = text("go: some unexpected trouble", ...passed(100));
    expect(failureLines(output)).toBe(tail(output, FALLBACK_TAIL_LINES));
    expect(failureLines(output).split("\n")).toHaveLength(FALLBACK_TAIL_LINES);
    expect(failureLines("")).toBe("");
  });

  test("more failure lines than the limit are cut from the end and counted in one line", () => {
    const failures = Array.from({ length: 5_000 }, (_, i) => [
      `--- FAIL: TestCase${i} (0.00s)`,
      `    case_test.go:${i}: case ${i} broke`,
    ]).flat();
    const output = text(...failures, "FAIL\texample.test/app/internal/many\t1.000s", ...passed(10));
    const lines = failureLines(output).split("\n");
    expect(lines).toHaveLength(FAILURE_LINE_LIMIT + 2 + FAILURE_TAIL_LINES);
    expect(lines.slice(0, FAILURE_LINE_LIMIT)).toEqual(failures.slice(0, FAILURE_LINE_LIMIT));
    expect(lines[FAILURE_LINE_LIMIT]).toBe(
      `(${failures.length + 1 - FAILURE_LINE_LIMIT} more lines of failures)`,
    );
    expect(lines[FAILURE_LINE_LIMIT + 1]).toBe("last lines of the output:");
  });

  test("a line longer than the limit is cut, in the failures, the last lines and the fallback", () => {
    const long = "s".repeat(200_000);
    const cut = `${"s".repeat(MESSAGE_LINE_CHARS)}… (${200_000 - MESSAGE_LINE_CHARS} more characters)`;
    const failing = text(`--- FAIL: TestLong (0.00s)`, `    long_test.go:1: ${long}`, long);
    const lines = failureLines(failing).split("\n");
    expect(lines[1]).toBe(
      `    long_test.go:1: ${"s".repeat(MESSAGE_LINE_CHARS - 20)}… (${200_000 - MESSAGE_LINE_CHARS + 20} more characters)`,
    );
    expect(lines.at(-1)).toBe(cut);
    expect(failureLines(text("no failure here", long))).toBe(`no failure here\n${cut}`);
    for (const line of lines) expect(line.length).toBeLessThan(MESSAGE_LINE_CHARS + 40);
  });

  test("a cut never splits a character in two", () => {
    const wide = "😀".repeat(MESSAGE_LINE_CHARS + 1);
    const [line] = failureLines(text("--- FAIL: TestWide (0.00s)", wide)).split("\n").slice(-1);
    expect(line).toBe(`${"😀".repeat(MESSAGE_LINE_CHARS)}… (1 more characters)`);
  });

  test("a very long output is read once, line by line", () => {
    const output = [passed(200_000), FAILED_TEST, passed(5)]
      .map((rows) => rows.join("\n"))
      .join("\n");
    const lines = failureLines(output).split("\n");
    expect(lines.slice(0, 5)).toEqual([...FAILED_TEST.slice(0, 4), FAILED_TEST[5]]);
    expect(lines).toHaveLength(5 + 1 + FAILURE_TAIL_LINES);
  });
});

describe("go test failures in the message: the checks that report them [REQ-023]", () => {
  const configOf = (root: string) =>
    loadGoConfig(root) as NonNullable<ReturnType<typeof loadGoConfig>>;
  const failing = goLines(
    "package model",
    'import "testing"',
    "func TestNamedInTheMessage(t *testing.T) {",
    '\tt.Fatal("the reason it broke")',
    "}",
  );

  test("GOTEST001 names the failed test, its reason and its package; the verdict is unchanged", () => {
    const root = goRepo({ "backend/internal/model/model_test.go": failing });
    const { violations, units } = runTests(root, configOf(root));
    expect(violations.map((v) => v.code)).toEqual(["GOTEST001"]);
    const lines = (violations[0]?.message ?? "").split("\n");
    expect(lines[0]).toBe("go test failed:");
    expect(lines[1]).toMatch(/^--- FAIL: TestNamedInTheMessage \(\d+\.\d+s\)$/);
    expect(lines[2]).toMatch(/^ {4}model_test\.go:4: the reason it broke$/);
    expect(lines[3]).toMatch(/^FAIL\texample\.test\/app\/internal\/model\t/);
    expect(lines).toContain("last lines of the output:");
    expect(units.size).toBe(0);
  });

  test("the coverage check that measures for the record fails with the same message, and the record then refuses", () => {
    const root = goRepo({ "backend/internal/model/model_test.go": failing });
    commitAll(root);
    const found = checkGoCoverage(root, loadTestsConfig(root));
    expect(found.map((v) => v.code)).toEqual(["GOTEST001"]);
    expect(found[0]?.message).toMatch(/^go test failed:\n--- FAIL: TestNamedInTheMessage /);
    expect(() => coverageRecord(root)).toThrow(
      /^Go coverage could not be measured: coverage\/go-coverage-summary\.json is missing; /,
    );
  });
});
