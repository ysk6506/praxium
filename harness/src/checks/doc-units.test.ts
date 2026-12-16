/** The unit table of ARCHITECTURE.md is kept equal to architecture.yaml by the machine (DOC110, TD-0016) [REQ-020]. */
import { describe, expect, test } from "vitest";
import { miniRepo } from "../test-support/mini-repo";
import { checkUnitTable } from "./doc-units";

const YAML_TEXT = `
units:
  core.kernel: {path: packages/core/src/kernel, may_import: []}
go:
  units:
    core.kernel: {path: backend/internal/kernel, may_import: []}
    core.model: {path: backend/internal/model, may_import: [core.kernel], test_may_import: [adapter.memstore]}
    adapter.memstore: {path: backend/internal/memstore, may_import: [core.kernel, core.model]}
`;

const HEAD = "| 단위 | 언어 | 경로 | 하는 일 | import해도 되는 것 |\n|---|---|---|---|---|\n";
const ROWS = {
  tsKernel: "| `core.kernel` | TypeScript | `packages/core/src/kernel` | ID | 없음 |",
  goKernel: "| `core.kernel` | Go | `backend/internal/kernel` | ID | 없음 |",
  model:
    "| `core.model` | Go | `backend/internal/model` | 타입 | `core.kernel`. 테스트 파일만 `adapter.memstore` (`test_may_import`) |",
  memstore:
    "| `adapter.memstore` | Go | `backend/internal/memstore` | 저장 | `core.kernel`, `core.model` |",
};

const codes = (rows: string[], config = YAML_TEXT): string[] => {
  const root = miniRepo(
    {
      "harness/config/architecture.yaml": config,
      "ARCHITECTURE.md": `# A\n\n${HEAD}${rows.join("\n")}\n\nafter\n`,
    },
    {},
  );
  return checkUnitTable(root).map((v) => `${v.code}:${v.message}`);
};

const ALL = Object.values(ROWS);

describe("the unit table matches architecture.yaml [REQ-020]", () => {
  test("a table that says what the yaml says passes, and a repository without one is left alone", () => {
    expect(codes(ALL)).toEqual([]);
    expect(checkUnitTable(miniRepo({}, {}))).toEqual([]);
  });

  test("a unit of the yaml with no row, and a row of no unit, are DOC110", () => {
    expect(codes(ALL.filter((row) => !row.startsWith("| `adapter.memstore`")))).toEqual([
      expect.stringContaining(
        "adapter.memstore (Go) is in harness/config/architecture.yaml but has no row",
      ),
    ]);
    expect(codes([...ALL, "| `core.ghost` | Go | `backend/internal/ghost` | x | 없음 |"])).toEqual([
      expect.stringContaining("core.ghost (Go) is in the table but not in"),
    ]);
  });

  test("a different folder or import list is DOC110, whatever the order of the names", () => {
    expect(
      codes(ALL.map((row) => row.replace("backend/internal/kernel", "backend/internal/k"))),
    ).toEqual([expect.stringContaining("the folder is backend/internal/k")]);
    expect(
      codes(
        ALL.map((row) => row.replace("`core.kernel`, `core.model`", "`core.model`, `core.kernel`")),
      ),
    ).toEqual([]);
    expect(
      codes(ALL.map((row) => row.replace("`core.kernel`, `core.model`", "`core.kernel`"))),
    ).toEqual([expect.stringContaining("may import core.kernel, ")]);
  });

  test("units that only tests may import are compared apart from the others", () => {
    expect(
      codes(
        ALL.map((row) => row.replace(". 테스트 파일만 `adapter.memstore` (`test_may_import`)", "")),
      ),
    ).toEqual([expect.stringContaining("tests may import none")]);
    expect(
      codes(ALL.map((row) => row.replace("`core.kernel`.", "`core.kernel`, `adapter.memstore`."))),
    ).toEqual([expect.stringContaining("may import adapter.memstore, core.kernel")]);
  });

  test("a row that lacks the import column is DOC110", () => {
    expect(codes(ALL.map((row) => row.replace(" | `core.kernel`, `core.model` |", " |")))).toEqual([
      expect.stringContaining("the row has 4 columns"),
    ]);
  });
});
