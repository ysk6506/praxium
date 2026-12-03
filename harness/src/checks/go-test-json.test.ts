import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, test } from "vitest";
import { findRoot } from "../common";
import { checks } from "../run-all";
import { GO_ARCHITECTURE, goLines, goRepo } from "../test-support/go-repo";
import { main as coverageMain, goCoverageReport } from "./coverage";
import { loadGoConfig } from "./go-config";
import { runTests, testFailureMessage } from "./go-cover";
import { failureLines, type GoResult, runTool } from "./go-run";
import {
  outputText,
  readEvents,
  SLOWEST_SHOWN,
  type TestEvent,
  timesNote,
  unfinishedLines,
} from "./go-test-json";
import { loadTestsConfig } from "./testguard";

const MOD = "example.test/m";
const PA = `${MOD}/a`;
const PB = `${MOD}/b`;

/** One output line of a package (`test` undefined) or of a test, as `go test -json` gives it. */
const said = (pkg: string, output: string, test?: string): TestEvent =>
  test === undefined
    ? { Action: "output", Package: pkg, Output: `${output}\n` }
    : { Action: "output", Package: pkg, Test: test, Output: `${output}\n` };
const ended = (action: string, pkg: string, elapsed: number, test?: string): TestEvent =>
  test === undefined
    ? { Action: action, Package: pkg, Elapsed: elapsed }
    : { Action: action, Package: pkg, Test: test, Elapsed: elapsed };
/** A test as `go test -json` reports it: run, its frame, what runs inside it, what it logged, its result line. */
function ranTest(
  pkg: string,
  name: string,
  result: "pass" | "fail",
  logs: string[],
  inside: TestEvent[] = [],
): TestEvent[] {
  return [
    { Action: "run", Package: pkg, Test: name },
    said(pkg, `=== RUN   ${name}`, name),
    ...inside,
    ...logs.map((line) => said(pkg, line, name)),
    said(pkg, `--- ${result.toUpperCase()}: ${name} (0.00s)`, name),
    ended(result, pkg, 0, name),
  ];
}
const streamOf = (events: TestEvent[]): string => events.map((e) => JSON.stringify(e)).join("\n");
const textOf = (events: TestEvent[], first: string[] = []): string =>
  outputText(readEvents(streamOf(events)), first);

/** A failing package with a failed subtest, a passing subtest and a passing test that logged, then a passing package. */
const FAILED_AND_PASSED: TestEvent[] = [
  { Action: "start", Package: PA },
  ...ranTest(
    PA,
    "TestOuter",
    "fail",
    [],
    [
      ...ranTest(PA, "TestOuter/inner", "fail", [
        "    a_test.go:7: passing log",
        "    a_test.go:8: want 3",
        "        got 4",
      ]),
      ...ranTest(PA, "TestOuter/ok", "pass", []),
    ],
  ),
  // A parallel test pauses and continues; neither adds a line.
  ...ranTest(
    PA,
    "TestTop",
    "fail",
    ["    a_test.go:13: the reason it broke"],
    [
      { Action: "pause", Package: PA, Test: "TestTop" },
      said(PA, "=== PAUSE TestTop", "TestTop"),
      { Action: "cont", Package: PA, Test: "TestTop" },
      said(PA, "=== CONT  TestTop", "TestTop"),
    ],
  ),
  ...ranTest(PA, "TestPasses", "pass", ["    a_test.go:15: hidden without -v"]),
  said(PA, "FAIL"),
  said(PA, "coverage: 0.0% of statements"),
  said(PA, `FAIL\t${PA}\t0.006s`),
  ended("fail", PA, 0.006),
  { Action: "start", Package: PB },
  ...ranTest(PB, "TestB", "pass", []),
  said(PB, "PASS"),
  said(PB, "coverage: 100.0% of statements"),
  said(PB, `ok  \t${PB}\t0.006s\tcoverage: 100.0% of statements`),
  ended("pass", PB, 0.007),
];

describe("go test -json read back as the text go test prints [REQ-023]", () => {
  test("a failed test shows what it logged under it, a failed subtest one level deeper; passed tests and passed packages' lines are left out", () => {
    expect(textOf(FAILED_AND_PASSED).split("\n")).toEqual([
      "--- FAIL: TestOuter (0.00s)",
      "    --- FAIL: TestOuter/inner (0.00s)",
      "        a_test.go:7: passing log",
      "        a_test.go:8: want 3",
      "            got 4",
      "--- FAIL: TestTop (0.00s)",
      "    a_test.go:13: the reason it broke",
      "FAIL",
      "coverage: 0.0% of statements",
      `FAIL\t${PA}\t0.006s`,
      `ok  \t${PB}\t0.006s\tcoverage: 100.0% of statements`,
    ]);
  });

  test("a build failure keeps its errors, then the package's FAIL line, and the message picks both", () => {
    const pc = `${MOD}/c`;
    const build = (output: string): TestEvent => ({
      Action: "build-output",
      ImportPath: `${pc} [${pc}.test]`,
      Output: `${output}\n`,
    });
    const events: TestEvent[] = [
      build(`# ${pc} [${pc}.test]`),
      build("c/c.go:4:2: not enough return values"),
      build("\thave ()"),
      build("\twant (int)"),
      { Action: "build-fail", ImportPath: `${pc} [${pc}.test]` },
      { Action: "start", Package: pc },
      said(pc, `FAIL\t${pc} [build failed]`),
      ended("fail", pc, 0),
    ];
    const text = textOf(events);
    expect(text.split("\n")).toEqual([
      `# ${pc} [${pc}.test]`,
      "c/c.go:4:2: not enough return values",
      "\thave ()",
      "\twant (int)",
      `FAIL\t${pc} [build failed]`,
    ]);
    expect(failureLines(text).split("\n").slice(0, 5)).toEqual(text.split("\n"));
  });

  test("a panic keeps the failed test and the panic; the message leaves the stack out as before", () => {
    const pd = `${MOD}/d`;
    const events: TestEvent[] = [
      { Action: "start", Package: pd },
      { Action: "run", Package: pd, Test: "TestPanics" },
      said(pd, "=== RUN   TestPanics", "TestPanics"),
      said(pd, "--- FAIL: TestPanics (0.00s)", "TestPanics"),
      said(pd, "panic: assignment to entry in nil map [recovered, repanicked]", "TestPanics"),
      { Action: "output", Package: pd, Test: "TestPanics", Output: "\n" },
      said(pd, "goroutine 6 [running]:", "TestPanics"),
      said(pd, "testing.tRunner.func1.2({0x1, 0x2})", "TestPanics"),
      said(pd, "\t/go/src/testing/testing.go:2125 +0x232", "TestPanics"),
      ended("fail", pd, 0, "TestPanics"),
      said(pd, `FAIL\t${pd}\t0.005s`),
      ended("fail", pd, 0.005),
    ];
    const text = textOf(events);
    expect(text.split("\n").slice(0, 3)).toEqual([
      "--- FAIL: TestPanics (0.00s)",
      "panic: assignment to entry in nil map [recovered, repanicked]",
      "",
    ]);
    expect(failureLines(text).split("\n").slice(0, 3)).toEqual([
      "--- FAIL: TestPanics (0.00s)",
      "panic: assignment to entry in nil map [recovered, repanicked]",
      `FAIL\t${pd}\t0.005s`,
    ]);
  });

  test("packages come in the order go test was given them, each in one piece, whatever order their events came in", () => {
    const pz = `${MOD}/z`;
    const interleaved: TestEvent[] = [
      { Action: "start", Package: pz },
      { Action: "start", Package: PA },
      { Action: "run", Package: pz, Test: "TestZ" },
      { Action: "run", Package: PA, Test: "TestA" },
      said(PA, "    a_test.go:3: a broke", "TestA"),
      said(pz, "    z_test.go:3: z broke", "TestZ"),
      said(pz, "--- FAIL: TestZ (0.00s)", "TestZ"),
      ended("fail", pz, 0, "TestZ"),
      said(pz, `FAIL\t${pz}\t0.1s`),
      ended("fail", pz, 0.1),
      said(PA, "--- FAIL: TestA (0.00s)", "TestA"),
      ended("fail", PA, 0, "TestA"),
      said(PA, `FAIL\t${PA}\t0.2s`),
      ended("fail", PA, 0.2),
    ];
    const blockA = ["--- FAIL: TestA (0.00s)", "    a_test.go:3: a broke", `FAIL\t${PA}\t0.2s`];
    const blockZ = ["--- FAIL: TestZ (0.00s)", "    z_test.go:3: z broke", `FAIL\t${pz}\t0.1s`];
    expect(textOf(interleaved).split("\n")).toEqual([...blockA, ...blockZ]);
    expect(textOf(interleaved, [pz]).split("\n")).toEqual([...blockZ, ...blockA]);
  });

  test("lines that are not events, and a last line cut off when the run stopped, are kept at the end", () => {
    const cut = `${streamOf(FAILED_AND_PASSED.slice(-5))}\nnot an event\n{"Action":"output","Pack`;
    const stream = readEvents(cut);
    expect(stream.plain).toEqual(["not an event", '{"Action":"output","Pack']);
    expect(readEvents('null\n[1]\n{"Output": "no action"}').plain).toHaveLength(3);
    expect(outputText(stream).split("\n")).toEqual([
      `ok  \t${PB}\t0.006s\tcoverage: 100.0% of statements`,
      "not an event",
      '{"Action":"output","Pack',
    ]);
  });
});

describe("where the time of the Go tests goes (GOTEST007) [REQ-023]", () => {
  test("the note names the whole run and the slowest packages and top-level tests, slowest first, ties by name", () => {
    const events: TestEvent[] = [
      ...["p1", "p2", "p3", "p4", "p5", "p6"].map((p, i) =>
        ended("pass", `${MOD}/${p}`, [3, 9, 1, 9, 5, 0.5][i] as number),
      ),
      ended("pass", MOD, 2),
      ended("pass", `${MOD}/p2`, 7, "TestSlow"),
      ended("fail", `${MOD}/p4`, 8, "TestSlow"),
      ended("pass", `${MOD}/p4`, 8.5, "TestSlow/sub"),
      ended("pass", `${MOD}/p1`, 1, "TestQuick"),
      ended("skip", `${MOD}/p1`, 0.25, "TestSkipped"),
      ended("pass", "other.example/x", 4, "TestOutside"),
      { Action: "run", Package: `${MOD}/p1`, Test: "TestUnfinished" },
    ];
    expect(SLOWEST_SHOWN).toBe(5);
    expect(timesNote(events, 612.34, MOD)).toBe(
      "NOTE coverage [GOTEST007] Go 테스트 612.3초. " +
        "오래 걸린 패키지: p2 9.0초, p4 9.0초, p5 5.0초, p1 3.0초, . 2.0초. " +
        "오래 걸린 테스트: p4 TestSlow 8.0초, p2 TestSlow 7.0초, other.example/x TestOutside 4.0초, p1 TestQuick 1.0초, p1 TestSkipped 0.3초.",
    );
    expect(timesNote([], 0.04, MOD)).toBe(
      "NOTE coverage [GOTEST007] Go 테스트 0.0초. 오래 걸린 패키지: 없음. 오래 걸린 테스트: 없음.",
    );
  });

  test("at a time-out, the packages that did not finish, the tests running in them and how many were waiting", () => {
    const at = (seconds: number): string =>
      new Date(Date.UTC(2026, 0, 1, 0, 0, seconds)).toISOString();
    const events: TestEvent[] = [
      { Action: "start", Package: PA, Time: at(0) },
      { Action: "start", Package: PB, Time: at(5) },
      { Action: "run", Package: PA, Test: "TestDone", Time: at(1) },
      ended("pass", PA, 1, "TestDone"),
      { Action: "run", Package: PA, Test: "TestSlow", Time: at(2) },
      { Action: "run", Package: PA, Test: "TestSlow/huge", Time: at(3) },
      // Parallel tests pause at t.Parallel: two still wait for a free slot, one got one at 100 s.
      ...["TestWaits", "TestResumed", "TestWaitsToo"].flatMap((name): TestEvent[] => [
        { Action: "run", Package: PA, Test: name, Time: at(4) },
        { Action: "pause", Package: PA, Test: name, Time: at(4) },
      ]),
      { Action: "cont", Package: PA, Test: "TestResumed", Time: at(100) },
      { Action: "run", Package: PB, Test: "TestB", Time: at(6) },
      ended("pass", PB, 4, "TestB"),
      ended("pass", PB, 5),
      { Action: "start", Package: `${MOD}/c` },
    ];
    const endedAt = Date.UTC(2026, 0, 1, 0, 10, 0);
    expect(unfinishedLines(events, endedAt, MOD, 60)).toEqual([
      "a 600.0s",
      "    TestSlow 598.0s",
      "    TestSlow/huge 597.0s",
      "    TestResumed 500.0s",
      "    (2 parallel tests waiting for a free slot)",
      "c",
    ]);
    expect(unfinishedLines(events, endedAt, MOD, 2)).toEqual([
      "a 600.0s",
      "    TestSlow 598.0s",
      "(4 more lines not finished)",
    ]);
  });

  test("the GOTEST001 message of a stopped run names what had not finished, before the failure lines", () => {
    const config = loadGoConfig(goRepo()) as NonNullable<ReturnType<typeof loadGoConfig>>;
    const pkg = `${config.module}/internal/model`;
    const stream = readEvents(
      streamOf([
        { Action: "start", Package: pkg, Time: "2026-01-01T00:00:00Z" },
        { Action: "run", Package: pkg, Test: "TestDouble", Time: "2026-01-01T00:00:30Z" },
      ]),
    );
    const stopped: GoResult = { ok: false, missing: false, timedOut: true, stdout: "", stderr: "" };
    const endedAt = Date.parse("2026-01-01T00:10:00Z");
    const lines = testFailureMessage(config, stopped, stream, endedAt).split("\n");
    expect(lines.slice(0, 4)).toEqual([
      "go test failed:",
      "go test was stopped at its time limit of 900 s; started and not finished, with the time since each started:",
      "internal/model 600.0s",
      "    TestDouble 570.0s",
    ]);
    const nothing = testFailureMessage(config, stopped, readEvents(""), endedAt).split("\n");
    expect(nothing.slice(1, 3)).toEqual([
      "go test was stopped at its time limit of 900 s; started and not finished, with the time since each started:",
      "(no package had started)",
    ]);
    const failed = testFailureMessage(config, { ...stopped, timedOut: false }, stream, endedAt);
    expect(failed).not.toContain("time limit");
  });

  test("a program stopped at its time limit gives back what it wrote until then", () => {
    const started = performance.now();
    const result = runTool(findRoot(), "sh", ["-c", "echo one; echo two; exec sleep 30"], 1500);
    expect(performance.now() - started).toBeLessThan(15_000);
    expect(result).toMatchObject({
      ok: false,
      missing: false,
      timedOut: true,
      stdout: "one\ntwo\n",
    });
    expect(runTool(findRoot(), "sh", ["-c", "echo fine"])).toMatchObject({
      ok: true,
      timedOut: false,
    });
  });
});

describe("the times and the messages of a real go test run [REQ-023]", () => {
  const configOf = (root: string) =>
    loadGoConfig(root) as NonNullable<ReturnType<typeof loadGoConfig>>;

  test("a passing run and a failing one both leave the note; a panic and a build error read as before", () => {
    const passing = goRepo();
    const run = runTests(passing, configOf(passing));
    expect(run.violations).toEqual([]);
    expect(run.notes).toHaveLength(1);
    expect(run.notes[0]).toMatch(
      /^NOTE coverage \[GOTEST007\] Go 테스트 \d+\.\d초\. 오래 걸린 패키지: /,
    );
    expect(run.notes[0]).toContain("internal/kernel TestKernel ");
    const panics = goLines(
      "package model",
      'import "testing"',
      "func TestPanics(t *testing.T) {",
      "\tvar m map[string]int",
      '\tm["x"] = 1',
      "}",
    );
    const broken = goRepo({
      "backend/internal/model/model_test.go": panics,
      "backend/cmd/app/broken.go": "package main\n\nfunc broken() int {\n\treturn\n}\n",
    });
    const failed = runTests(broken, configOf(broken));
    expect(failed.violations.map((v) => v.code)).toEqual(["GOTEST001"]);
    expect(failed.notes).toHaveLength(1);
    const lines = (failed.violations[0]?.message ?? "").split("\n");
    expect(lines).toContain("--- FAIL: TestPanics (0.00s)");
    expect(lines.some((l) => l.startsWith("panic: assignment to entry in nil map"))).toBe(true);
    expect(lines.some((l) => l.startsWith("# example.test/app/cmd/app"))).toBe(true);
    expect(lines).toContain("cmd/app/broken.go:4:2: not enough return values");
    expect(lines.some((l) => l.startsWith("goroutine "))).toBe(false);
  }, 60_000);

  test("the coverage check hands the note to run-all and to its own command line, as a note and not a failure", () => {
    const root = goRepo({
      "harness/config/architecture.yaml": GO_ARCHITECTURE.replace(
        "units: {}",
        [
          "units: {}",
          "node_builtins: []",
          "third_party: {}",
          "test_only: []",
          "nondeterminism_allowed: []",
          "source_roots: [packages]",
          "alias_prefix: '@x/'",
          "alias_target: packages",
        ].join("\n"),
      ),
      "harness/config/tests.yaml": readFileSync(
        path.join(findRoot(), "harness/config/tests.yaml"),
        "utf8",
      ),
      "harness/config/coverage-floor.json": '{"go:core.kernel": 100, "go:core.model": 90}',
      "coverage/coverage-summary.json": "{}",
    });
    expect(goCoverageReport(root, loadTestsConfig(root)).notes).toHaveLength(1);
    const notes: string[] = [];
    const coverage = checks(root, undefined, true, notes).find(([name]) => name === "coverage");
    expect(coverage?.[1]()).toEqual([]);
    expect(notes.filter((n) => n.includes("[GOTEST007]"))).toHaveLength(1);
    const printed: string[] = [];
    expect(coverageMain(["--root", root], (line) => printed.push(line))).toBe(0);
    expect(printed[0]).toBe("OK   coverage");
    expect(printed[1]).toMatch(/^NOTE coverage \[GOTEST007\] /);
  }, 60_000);
});
