/** Changes of the shared copies say what happens to them: UPS001 and UPS002 [REQ-021]. */
import { execFileSync } from "node:child_process";
import { describe, expect, test } from "vitest";
import { commitAll, miniRepo, writeFiles } from "../test-support/mini-repo";
import { LEDGER, queue, run } from "./upstream";

const LEDGER_TEXT = (entries: string): string => `entries:\n${entries}`;
const GOOD = '  - {adr: "0001", state: to_port, note: "carry the new rule over"}\n';

function repo(ledger = LEDGER_TEXT(GOOD)): string {
  const root = miniRepo(
    {
      "harness/config/shared-paths.txt": "# shared\nharness/src/**\npackages/core/src/kernel/**\n",
      [LEDGER]: ledger,
      "harness/src/a.ts": "export const a = 1;\n",
      "apps/web/src/b.ts": "export const b = 1;\n",
    },
    { "package.json": "{}\n" },
  );
  commitAll(root);
  return root;
}

const codes = (root: string, base?: string): string[] => run(root, base).map((v) => v.code);

describe("a change of a shared path says what happens to it [REQ-021]", () => {
  test("a change of a shared path without a ledger entry is UPS001", () => {
    const root = repo();
    writeFiles(root, { "harness/src/a.ts": "export const a = 2;\n" });
    expect(codes(root, "HEAD")).toEqual(["UPS001"]);
    writeFiles(root, { "packages/core/src/kernel/new.ts": "export const k = 1;\n" });
    expect(codes(root, "HEAD")).toEqual(["UPS001"]);
  });

  test("the same change with the ledger edited passes, and a change elsewhere needs nothing", () => {
    const root = repo();
    writeFiles(root, {
      "harness/src/a.ts": "export const a = 2;\n",
      [LEDGER]: LEDGER_TEXT(
        `${GOOD}  - {adr: "0002", state: local, note: "only this repository has it"}\n`,
      ),
    });
    expect(codes(root, "HEAD")).toEqual([]);
    const other = repo();
    writeFiles(other, { "apps/web/src/b.ts": "export const b = 2;\n" });
    expect(codes(other, "HEAD")).toEqual([]);
  });

  test("without a base only the ledger is read", () => {
    const root = repo();
    writeFiles(root, { "harness/src/a.ts": "export const a = 2;\n" });
    expect(codes(root)).toEqual([]);
  });
});

describe("the ledger is well formed [REQ-021]", () => {
  test.each([
    ["a bad ADR number", '  - {adr: "46", state: local, note: "x"}\n'],
    ["an unknown state", '  - {adr: "0001", state: later, note: "x"}\n'],
    ["a ported entry without a ref", '  - {adr: "0001", state: ported}\n'],
    ["a waiting entry without a note", '  - {adr: "0001", state: to_port}\n'],
    ["a local entry without a note", '  - {adr: "0001", state: local}\n'],
  ])("%s is UPS002", (_name, entry) => {
    expect(codes(repo(LEDGER_TEXT(entry)))).toEqual(["UPS002"]);
  });

  test("a ported entry with a ref is fine, and the queue lists only what waits", () => {
    const text = LEDGER_TEXT(`${GOOD}  - {adr: "0002", state: ported, ref: "abc123"}\n`);
    const root = repo(text);
    expect(codes(root)).toEqual([]);
    expect(queue(root).map((e) => e.adr)).toEqual(["0001"]);
    expect(execFileSync("git", ["-C", root, "status", "--short"], { encoding: "utf8" })).toBe("");
  });
});
