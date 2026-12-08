/**
 * Drives the test lock (test-lock.ts) in harness meta-tests. The lock is off in the product (ADR-0169), so
 * testguard.ts no longer runs it; these helpers run it as testguard.ts did, to keep its code tested.
 */
import path from "node:path";
import { today, type Violation } from "../common";
import { applyLock, baseViolations, lockViolations } from "../checks/test-lock";
import { currentUnits } from "../checks/test-units";
import { run as guard, loadTestsConfig } from "../checks/testguard";

export const LOCK_FILE = "harness/config/test-lock.json";

/** Test integrity plus the lock, with the lock at LOCK_FILE. */
export function runWithLock(root: string, base?: string): Violation[] {
  return [
    ...guard(root, base),
    ...lockViolations(root, LOCK_FILE, currentUnits(root, loadTestsConfig(root))),
    ...(base ? baseViolations(root, LOCK_FILE, base) : []),
  ];
}

/** The old `lock` command: returns the keys it refused. */
export function lockTests(root: string, amend?: string, now: string = today()): string[] {
  const adr = amend === undefined ? undefined : path.basename(amend);
  return applyLock(root, LOCK_FILE, currentUnits(root, loadTestsConfig(root)), adr, now);
}
