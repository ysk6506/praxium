import { describe, expect, test } from "vitest";
import { isAdvisory } from "./advisory";
import { finish, type Violation } from "./common";

const v = (code: string): Violation => ({ code, path: "x.md", line: 1, message: "m", fix: "f" });

describe("notices instead of failures [REQ-020] (ADR-0169)", () => {
  test("the listed codes and families are notices; the rest still fail", () => {
    for (const code of ["COV001", "COV006", "GOCOV003", "TRACE004", "DOC010", "DOC090", "PROT002"])
      expect(isAdvisory(code)).toBe(true);
    for (const code of ["DOC031", "DOC094", "DOC095", "DOC099", "PROT001", "TEST001", "GOTEST004"])
      expect(isAdvisory(code)).toBe(false);
  });

  test("a requirement with no test, a stale 예정 and a tag that links nothing fail the run [REQ-023] (ADR-0268)", () => {
    for (const code of ["TRACE001", "TRACE006", "TRACE007"]) {
      expect(isAdvisory(code)).toBe(false);
      const lines: string[] = [];
      expect(finish("traceability", [v(code)], (l) => lines.push(l))).toBe(1);
      expect(lines[0]).toBe("FAIL traceability: 1 violation(s)\n");
      expect(lines.some((l) => l.startsWith("NOTE "))).toBe(false);
    }
  });

  test("a run with only notices passes and prints NOTE lines", () => {
    const lines: string[] = [];
    expect(finish("docs", [v("DOC010"), v("COV001")], (l) => lines.push(l))).toBe(0);
    expect(lines[0]).toBe("OK   docs");
    expect(lines.filter((l) => l.startsWith("NOTE docs "))).toHaveLength(2);
  });

  test("one failure among notices still fails the run", () => {
    const lines: string[] = [];
    expect(finish("docs", [v("DOC010"), v("DOC094")], (l) => lines.push(l))).toBe(1);
    expect(lines[0]).toBe("FAIL docs: 1 violation(s)\n");
    expect(lines.some((l) => l.startsWith("NOTE docs "))).toBe(true);
  });
});
