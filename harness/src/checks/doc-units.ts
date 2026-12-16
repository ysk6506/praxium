/**
 * The unit table of ARCHITECTURE.md against harness/config/architecture.yaml (DOC110, TD-0016). The table says, for each unit,
 * its language, its folder and what it may import; the yaml is what the architecture check enforces. A table that has
 * drifted from the yaml misleads every reader who trusts it, and a hash stamp on the document does not notice (it only
 * says someone looked), so the machine compares the two.
 *
 * The last column is read as: the units named in backticks before the words `테스트 파일만` are `may_import`, the ones after
 * them are `test_may_import`, and `없음` before those words means no unit. Anything else in the cell is prose.
 */
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { loadYaml, type Violation, violation } from "../common";

const DOC = "ARCHITECTURE.md";
const CONFIG = "harness/config/architecture.yaml";
const TEST_ONLY = "테스트 파일만";

interface Unit {
  readonly path: string;
  readonly may_import?: readonly string[];
  readonly test_may_import?: readonly string[];
}

interface Config {
  readonly units?: Record<string, Unit>;
  readonly go?: { readonly units?: Record<string, Unit> };
}

interface Row {
  readonly line: number;
  readonly name: string;
  readonly language: string;
  readonly folder: string;
  readonly cells: number;
  readonly last: string;
}

/** The units named in backticks: `core.kernel`, `adapter.*`, `harness`. Other words in backticks (`test_may_import`) are prose. */
const names = (text: string): string[] =>
  [...text.matchAll(/`([a-z]+(?:\.[\w*]+)+|harness)`/g)].map((m) => m[1] as string);

/** The rows of the unit table: from the header that starts `| 단위 | 언어 |` until the first line that is not a row. */
function rowsOf(text: string): Row[] {
  const lines = text.split("\n");
  const start = lines.findIndex((l) => /^\|\s*단위\s*\|\s*언어\s*\|/.test(l));
  if (start < 0) return [];
  const rows: Row[] = [];
  for (let k = start + 2; k < lines.length && (lines[k] as string).startsWith("|"); k++) {
    const cells = (lines[k] as string).split("|").slice(1, -1);
    const clean = (i: number): string => (cells[i] ?? "").trim().replaceAll("`", "");
    rows.push({
      line: k + 1,
      name: clean(0),
      language: clean(1),
      folder: clean(2),
      cells: cells.length,
      last: (cells[cells.length - 1] ?? "").trim(),
    });
  }
  return rows;
}

const sorted = (list: readonly string[]): string => [...new Set(list)].sort().join(", ") || "none";

/** What a row says the unit may import and what its tests may import besides. */
function importsOf(cell: string): { may: string[]; test: string[] } {
  const at = cell.indexOf(TEST_ONLY);
  return at < 0
    ? { may: names(cell), test: [] }
    : { may: names(cell.slice(0, at)), test: names(cell.slice(at)) };
}

function compareRow(row: Row, unit: Unit): Violation[] {
  const where = `${row.name} (${row.language})`;
  const problem = (message: string, fix: string): Violation[] => [
    violation("DOC110", DOC, row.line, `${where}: ${message}`, fix),
  ];
  if (row.cells !== 5)
    return problem(
      `the row has ${row.cells} columns, the table has 5`,
      "Give the row the columns of the header; the last one says what the unit may import.",
    );
  if (unit.path !== row.folder)
    return problem(
      `the folder is ${row.folder}, ${CONFIG} says ${unit.path}`,
      "Write the folder of the yaml.",
    );
  const { may, test } = importsOf(row.last);
  const issues: Violation[] = [];
  if (sorted(may) !== sorted(unit.may_import ?? []))
    issues.push(
      ...problem(
        `may import ${sorted(may)}, ${CONFIG} says ${sorted(unit.may_import ?? [])}`,
        "Make the last column list exactly the may_import of the unit.",
      ),
    );
  if (sorted(test) !== sorted(unit.test_may_import ?? []))
    issues.push(
      ...problem(
        `tests may import ${sorted(test)}, ${CONFIG} says ${sorted(unit.test_may_import ?? [])}`,
        `After the words "${TEST_ONLY}" list exactly the test_may_import of the unit (\`test_may_import\`).`,
      ),
    );
  return issues;
}

/** DOC110 over the unit table of ARCHITECTURE.md; nothing when the repository has no such table or config. */
export function checkUnitTable(root: string): Violation[] {
  if (!existsSync(path.join(root, DOC)) || !existsSync(path.join(root, CONFIG))) return [];
  const config = loadYaml<Config>(path.join(root, CONFIG));
  const rows = rowsOf(readFileSync(path.join(root, DOC), "utf8"));
  if (rows.length === 0) return [];
  const out: Violation[] = [];
  const seen = new Set<string>();
  for (const row of rows) {
    const units = row.language === "Go" ? config.go?.units : config.units;
    const unit = units?.[row.name];
    seen.add(`${row.language}:${row.name}`);
    if (unit) out.push(...compareRow(row, unit));
    else
      out.push(
        violation(
          "DOC110",
          DOC,
          row.line,
          `${row.name} (${row.language}) is in the table but not in ${CONFIG}`,
          "Delete the row or add the unit to the yaml.",
        ),
      );
  }
  const missing = [
    ...Object.keys(config.units ?? {}).map((n) => ["TypeScript", n] as const),
    ...Object.keys(config.go?.units ?? {}).map((n) => ["Go", n] as const),
  ].filter(([language, name]) => !seen.has(`${language}:${name}`));
  for (const [language, name] of missing)
    out.push(
      violation(
        "DOC110",
        DOC,
        0,
        `${name} (${language}) is in ${CONFIG} but has no row in the unit table`,
        "Add a row for the unit.",
      ),
    );
  return out;
}
