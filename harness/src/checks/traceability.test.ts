import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, test } from "vitest";
import { findRoot } from "../common";
import { miniRepo } from "../test-support/mini-repo";
import { main, plannedRequirements, report, run } from "./traceability";

const REAL = findRoot();
const read = (file: string) => readFileSync(path.join(REAL, file), "utf8");
const REQS = (second: string) =>
  `| ID | x |\n|---|---|\n| REQ-001 | a |\n| REQ-002 | ${second} |\n`;
const SPEC = (title: string) =>
  `import { describe, expect, test } from "vitest";\ndescribe("${title}", () => {\n  test("t", () => {\n    expect(1 + 1).toBe(2);\n  });\n});\n`;

function repo(second: string, files: Record<string, string> = {}): string {
  return miniRepo(
    {
      "harness/config/tests.yaml": read("harness/config/tests.yaml"),
      "docs/product-specs/requirements.md": REQS(second),
      "tests/spec/a.test.ts": SPEC("a [REQ-001]"),
      ...files,
    },
    {},
  );
}

const PLANNED = "**예정(ADR-0007)** later";
const ADR = { "docs/design-docs/adr/0007-later.md": "# later\n" };

describe("planned requirements in the traceability check [REQ-023] [REQ-025]", () => {
  test("a planned requirement without a test is listed, not failed", () => {
    const root = repo(PLANNED, ADR);
    expect(run(root)).toEqual([]);
    expect([...plannedRequirements(root)]).toEqual([["REQ-002", "ADR-0007"]]);
    expect(report(root).planned.join("\n")).toContain("REQ-002 (ADR-0007)");
  });

  test("the same requirement without the marker still fails", () => {
    expect(run(repo("later", ADR)).map((v) => v.code)).toEqual(["TRACE001"]);
  });

  test("a planned requirement must cite an ADR that exists", () => {
    expect(run(repo(PLANNED)).map((v) => v.code)).toEqual(["TRACE005"]);
  });

  test("a planned requirement that a test already cites must drop the marker", () => {
    const root = repo(PLANNED, { ...ADR, "tests/spec/b.test.ts": SPEC("b [REQ-002]") });
    expect(run(root).map((v) => v.code)).toEqual(["TRACE006"]);
    expect(report(root).planned).toEqual([]);
  });
});

describe("the traceability gaps that fail the check [REQ-023] [REQ-025] (ADR-0268)", () => {
  // main() looks for the root of a repository, which has a package.json.
  const PKG = { "package.json": "{}\n" };
  const verdict = (root: string) => {
    const lines: string[] = [];
    const code = main(["--root", root], (l) => lines.push(l));
    return { code, text: lines.join("\n") };
  };

  test.each([
    ["TRACE001", () => repo("later", { ...ADR, ...PKG })],
    [
      "TRACE006",
      () => repo(PLANNED, { ...ADR, ...PKG, "tests/spec/b.test.ts": SPEC("b [REQ-002]") }),
    ],
  ])("%s is a failure of the run, not a NOTE", (id, make) => {
    const { code, text } = verdict(make());
    expect(code).toBe(1);
    expect(text).toContain("FAIL traceability: 1 violation(s)");
    expect(text).toContain(id);
    expect(text).not.toContain("NOTE ");
  });

  test.each([
    [
      "TRACE002",
      () =>
        repo("later", { ...ADR, ...PKG, "tests/spec/b.test.ts": SPEC("b [REQ-002] [REQ-009]") }),
    ],
    ["TRACE003", () => repo(PLANNED, { ...ADR, ...PKG, "tests/spec/b.test.ts": SPEC("b") })],
    [
      "TRACE004",
      () =>
        repo(PLANNED, {
          ...ADR,
          ...PKG,
          "docs/product-specs/requirements-more.md": "| REQ-001 | again |\n",
        }),
    ],
    ["TRACE005", () => repo(PLANNED, PKG)],
  ])("%s is a failure of the run, not a NOTE", (id, make) => {
    const { code, text } = verdict(make());
    expect(code).toBe(1);
    expect(text).toContain("FAIL traceability: 1 violation(s)");
    expect(text).toContain(id);
    expect(text).not.toContain("NOTE ");
  });

  test("a planned requirement without a test still passes", () => {
    const { code, text } = verdict(repo(PLANNED, { ...ADR, ...PKG }));
    expect(code).toBe(0);
    expect(text).toContain("OK   traceability");
  });
});

describe("requirement ids with four digits are read like the others [REQ-025]", () => {
  const rows = (...ids: string[]) =>
    `| ID | x |\n|---|---|\n${ids.map((id) => `| ${id} | a |\n`).join("")}`;
  const four = (requirements: string, files: Record<string, string> = {}) =>
    repo("unused", { "docs/product-specs/requirements.md": requirements, ...files });

  test("a four-digit requirement without a test fails", () => {
    const found = run(four(rows("REQ-001", "REQ-1002")));
    expect(found.map((v) => v.code)).toEqual(["TRACE001"]);
    expect(found[0]?.message).toContain("REQ-1002");
  });

  test("a four-digit citation covers its own requirement, not the one its first three digits name", () => {
    const root = four(rows("REQ-001", "REQ-205", "REQ-2052"), {
      "tests/spec/b.test.ts": SPEC("b [REQ-2052]"),
    });
    expect(run(root).map((v) => v.message)).toEqual(["REQ-205 has no test"]);
  });

  test("a four-digit id that is no requirement is TRACE002 with the whole number", () => {
    const root = four(rows("REQ-001", "REQ-205"), {
      "tests/spec/b.test.ts": SPEC("b [REQ-205] [REQ-2052]"),
    });
    expect(run(root).map((v) => v.message)).toEqual(["REQ-2052 is not a requirement"]);
  });

  test("a four-digit planned requirement is listed, not failed", () => {
    const root = four(`${rows("REQ-001")}| REQ-1002 | ${PLANNED} |\n`, ADR);
    expect(run(root)).toEqual([]);
    expect([...plannedRequirements(root)]).toEqual([["REQ-1002", "ADR-0007"]]);
  });
});
