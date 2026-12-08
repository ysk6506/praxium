/**
 * Test integrity (REQ-023, ADR-0004): stop anyone from making tests pass by changing the tests.
 *
 * Defense in depth: static rules on test code (test-rules.ts) and rules on the test configuration
 * (test-config.ts). The test lock (test-lock.ts, TLOCK*) is off since ADR-0169: an existing test may be
 * changed without an amendment ADR. The last step — someone editing harness/ itself — is closed by
 * protected paths plus code-owner review (ADR-0005).
 */
import path from "node:path";
import { findRoot, finish, flag, isMain, loadYaml, parseArgs, type Violation } from "../common";
import { configViolations, type TestConfigRules } from "./test-config";
import { staticViolations } from "./test-rules";
import { testFiles, type UnitGlobs } from "./test-units";

const CONFIG_PATH = "harness/config/tests.yaml";

export interface TestsConfig extends UnitGlobs, TestConfigRules {
  readonly coverage_summary: string;
  readonly coverage_floor: string;
  readonly min_floor: number;
  readonly max_ignore_comments: number;
}

export const loadTestsConfig = (root: string): TestsConfig =>
  loadYaml<TestsConfig>(path.join(root, CONFIG_PATH));

/** `base` is kept for the callers; the only rule that read it was the test lock (off since ADR-0169). */
export function run(root: string, _base?: string): Violation[] {
  const config = loadTestsConfig(root);
  return [
    ...testFiles(root, config).flatMap((file) => staticViolations(root, file)),
    ...configViolations(root, config),
  ];
}

export function main(argv: readonly string[], out: (line: string) => void = console.log): number {
  const { flags } = parseArgs(argv);
  const root = findRoot(flag(flags, "root"));
  return finish("test-integrity", run(root, flag(flags, "base")), out);
}

if (isMain(import.meta.url)) process.exit(main(process.argv.slice(2)));
