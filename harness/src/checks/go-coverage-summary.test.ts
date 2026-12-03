import { chmodSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, test } from "vitest";
import { findRoot, git } from "../common";
import { GO_ARCHITECTURE, goLines, goRepo } from "../test-support/go-repo";
import { commitAll } from "../test-support/mini-repo";
import { checkGoCoverage } from "./coverage";
import { runTool } from "./go-run";
import { recordCoverage } from "./quality";
import { RECORD_FILE } from "./quality-facts";
import { coverageRecord, GO_SUMMARY_FILE } from "./quality-go";
import { loadTestsConfig } from "./testguard";

const REAL_TESTS = readFileSync(path.join(findRoot(), "harness/config/tests.yaml"), "utf8");
const MODEL = "backend/internal/model";
/** Floors the healthy fixture meets exactly: no GOCOV finding, so what a test sees is the run itself. */
const FLOORS = JSON.stringify({ "go:core.kernel": 100, "go:core.model": 90 });
/** One statement of three is run: 33.333…%, which the record keeps as 33.33. */
const ONE_IN_THREE = goLines(
  "// Package model sits on the kernel.",
  "package model",
  "",
  'import "example.test/app/internal/kernel"',
  "",
  "// Double doubles the answer.",
  "func Double() int { return 2 * kernel.Answer() }",
  "",
  "// Unused is never called.",
  "func Unused() int { return 1 }",
  "",
  "// Spare is never called either.",
  "func Spare() int { return 3 }",
);
const FAILING = goLines(
  "package model",
  'import "testing"',
  'func TestDouble(t *testing.T) { t.Fatal("red") }',
);
const MISSING = /is missing; run `pnpm tsx harness\/src\/run-all\.ts --with-coverage`/;

/** The TypeScript half of architecture.yaml, with no unit: the record reads it for the TypeScript summary. */
const NO_TS_UNITS = [
  "units: {}",
  "node_builtins: []",
  "third_party: {}",
  "test_only: []",
  "nondeterminism_allowed: []",
  "source_roots: [packages]",
  "alias_prefix: '@x/'",
  "alias_target: packages",
].join("\n");

/** A Go repository whose coverage can be recorded: the real tests.yaml names the TypeScript summary, here empty. */
function recordableRepo(files: Record<string, string> = {}): string {
  return goRepo({
    ".gitignore": "coverage/\n",
    "harness/config/architecture.yaml": GO_ARCHITECTURE.replace("units: {}", NO_TS_UNITS),
    "harness/config/tests.yaml": REAL_TESTS,
    "harness/config/coverage-floor.json": FLOORS,
    "coverage/coverage-summary.json": "{}",
    ...files,
  });
}

const goCheckCodes = (root: string): string[] =>
  checkGoCoverage(root, loadTestsConfig(root)).map((v) => v.code);
const headIn = (root: string): string | undefined => git(root, "rev-parse", "HEAD")?.trim();
const summaryIn = (root: string): unknown =>
  JSON.parse(readFileSync(path.join(root, GO_SUMMARY_FILE), "utf8"));
const writeSummaryIn = (root: string, summary: unknown): void =>
  writeFileSync(path.join(root, GO_SUMMARY_FILE), JSON.stringify(summary));

describe("Go coverage is measured once and recorded from what the check left [REQ-023] [REQ-024]", () => {
  test("the coverage check leaves what it measured on this commit, and the record writes exactly that", () => {
    const root = recordableRepo({ [`${MODEL}/model.go`]: ONE_IN_THREE });
    commitAll(root);
    // A unit below its floor is a finding of the check, not a failed run: the measurement stands.
    expect(goCheckCodes(root)).toEqual(["GOCOV001"]);
    const units = { "go:core.kernel": 100, "go:core.model": 33.33 };
    expect(summaryIn(root)).toEqual({ commit: headIn(root), units });
    expect(JSON.parse(recordCoverage(root)).units).toEqual(units);
    expect(JSON.parse(readFileSync(path.join(root, RECORD_FILE), "utf8")).units).toEqual(units);
  }, 60_000);

  test("a failed Go run leaves no summary and removes the one an earlier run left", () => {
    const root = recordableRepo();
    commitAll(root);
    expect(goCheckCodes(root)).toEqual([]);
    expect(existsSync(path.join(root, GO_SUMMARY_FILE))).toBe(true);
    writeFileSync(path.join(root, MODEL, "model_test.go"), FAILING);
    expect(goCheckCodes(root)).toEqual(["GOTEST001"]);
    expect(existsSync(path.join(root, GO_SUMMARY_FILE))).toBe(false);
    expect(() => recordCoverage(root)).toThrow(MISSING);
    expect(existsSync(path.join(root, RECORD_FILE))).toBe(false);
  }, 60_000);

  test("the record refuses a summary measured on another commit", () => {
    const root = recordableRepo();
    commitAll(root);
    expect(goCheckCodes(root)).toEqual([]);
    const measuredOn = headIn(root);
    writeFileSync(path.join(root, "notes.txt"), "a later commit\n");
    commitAll(root, "later");
    expect(headIn(root)).not.toBe(measuredOn);
    expect(() => recordCoverage(root)).toThrow(
      `was measured on ${measuredOn}, but HEAD is ${headIn(root)}; run`,
    );
    expect(existsSync(path.join(root, RECORD_FILE))).toBe(false);
  }, 60_000);

  test("without a summary the record fails and names the command that makes it", () => {
    const root = recordableRepo();
    commitAll(root);
    expect(() => recordCoverage(root)).toThrow(MISSING);
    expect(() => coverageRecord(root)).toThrow(/^Go coverage could not be measured: /);
  });

  test("a checkout without a commit leaves no summary, and no summary can match it", () => {
    const root = recordableRepo();
    // A summary from before is removed even though this run passes: it goes before the tests start.
    writeSummaryIn(root, { commit: "f".repeat(40), units: { "go:core.model": 1 } });
    expect(goCheckCodes(root)).toEqual([]);
    expect(existsSync(path.join(root, GO_SUMMARY_FILE))).toBe(false);
    writeSummaryIn(root, { commit: "0".repeat(40), units: {} });
    expect(() => coverageRecord(root)).toThrow("but HEAD is unknown");
  }, 60_000);

  test.each([
    ["not JSON", "{"],
    ["null", "null"],
    ["no commit", '{"units": {}}'],
    ["units that are a list", '{"commit": "c", "units": []}'],
    ["a value that is not a number", '{"commit": "c", "units": {"go:core.model": "97"}}'],
  ])("a malformed summary fails instead of being read: %s", (_name, text) => {
    const root = recordableRepo();
    commitAll(root);
    mkdirSync(path.join(root, "coverage"), { recursive: true });
    writeFileSync(path.join(root, GO_SUMMARY_FILE), text);
    expect(() => coverageRecord(root)).toThrow(`${GO_SUMMARY_FILE} must look like`);
  });

  test("the record runs no Go test: a `go` on the PATH is never started", () => {
    const root = recordableRepo();
    commitAll(root);
    const values = { "go:core.kernel": 12.34, "go:core.model": 56.78 };
    writeSummaryIn(root, { commit: headIn(root), units: values });
    const bin = path.join(root, "fake-bin");
    const marker = path.join(root, "go-was-started");
    mkdirSync(bin);
    writeFileSync(path.join(bin, "go"), `#!/bin/sh\necho "$@" > '${marker}'\nexit 1\n`);
    chmodSync(path.join(bin, "go"), 0o755);
    const before = process.env.PATH;
    process.env.PATH = `${bin}${path.delimiter}${before ?? ""}`;
    try {
      // The fake is what a Go run would start: the harness's own way of starting `go` finds it.
      expect(runTool(root, "go", ["version"]).ok).toBe(false);
      expect(existsSync(marker)).toBe(true);
      rmSync(marker);
      expect(JSON.parse(recordCoverage(root)).units).toEqual(values);
    } finally {
      if (before === undefined) delete process.env.PATH;
      else process.env.PATH = before;
    }
    expect(existsSync(marker)).toBe(false);
  });
});
