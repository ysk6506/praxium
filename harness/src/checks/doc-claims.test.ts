import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, test } from "vitest";
import { findRoot } from "../common";
import { ADR_DIR, adr, docsRepo, front, TODAY } from "../test-support/docs-repo";
import { run } from "./docs";

const OPENAPI = JSON.stringify({
  paths: {
    "/v1/worlds/{id}": { get: {}, put: {} },
    "/v1/worlds/{id}:copy": { post: {} },
    "/v1/worlds/{id}:move": { post: {} },
  },
});
const repo = (guide: string, extra: Record<string, string> = {}): string =>
  docsRepo({
    "docs/guide.md": `${front()}# G\n${guide}\n`,
    "backend/internal/contract/openapi/openapi.json": OPENAPI,
    "packages/core/src/impact.ts": "export function impactOf(): number {\n  return 1;\n}\n",
    "packages/core/src/other.ts": "export const other = 1;\n",
    "backend/cmd/main.go": 'package main\n\nvar _ = os.Getenv("PRAXIUM_PORT")\n',
    "harness/src/note.ts": 'export const N = "NOTE x [QUAL001] y";\n',
    ...extra,
  });
const messages = (root: string): string[] =>
  run(root, TODAY)
    .filter((v) => v.code === "DOC094")
    .map((v) => v.message);

describe("what a document names must exist [REQ-020]", () => {
  test("things that exist pass: env var, script, route, rule code, symbol, ADR", () => {
    const root = repo(
      [
        "`PRAXIUM_PORT` sets it. Run `pnpm check`, `pnpm install` and `pnpm tsx x.ts`.",
        "`GET /v1/worlds/:id` and `PUT /v1/worlds/{id}` and `POST /v1/worlds/{kg}:copy`.",
        "Codes `ARCH010` and `QUAL001`. `impact.ts`의 `impactOf`, `impactOf`(`impact.ts`).",
        "ADR-0001 and REQ-001 stay quiet when they exist.",
      ].join("\n"),
      {
        [`${ADR_DIR}/0001-x.md`]: adr(),
        "docs/product-specs/requirements.md": `${front()}| REQ-001 | x |\n`,
        "docs/index.md": `${front()}[g](guide.md) [d](design-docs/adr/) [r](product-specs/requirements.md)\n`,
      },
    );
    expect(messages(root)).toEqual([]);
  });

  test("an unknown environment variable, script or rule code fails", () => {
    const found = messages(repo("`PRAXIUM_GONE` and `pnpm nothing` and `ARCH999`."));
    expect(found).toHaveLength(3);
    expect(found.join("\n")).toMatch(/PRAXIUM_GONE.*pnpm nothing.*ARCH999/s);
  });

  const asGuide = (text: string, extra: Record<string, string> = {}): string =>
    repo("nothing", { "docs/guides/api.md": `${front()}# API\n${text}\n`, ...extra });

  test("a route of a guide fails when the contract lacks it, has it under another method or under another verb", () => {
    const found = messages(
      asGuide("`PATCH /v1/worlds/:id` and `GET /v1/gone` and `POST /v1/worlds/{id}:erase`."),
    );
    expect(found).toHaveLength(3);
    expect(
      messages(asGuide("`POST /v1/worlds/{id}:move` and `POST /v1/worlds/main:copy`.")),
    ).toEqual([]);
  });

  test("a design document may name a route that is planned: only the documents of route_docs are checked", () => {
    expect(messages(repo("`GET /v1/planned` is coming."))).toEqual([]);
  });

  test("a route the server answers outside the contract counts while the Go code has its path", () => {
    const entrance = "`POST /v1/hooks/{id}:receive`";
    const config = (go: string): Record<string, string> => ({
      "harness/config/docs.yaml": readFileSync(
        path.join(findRoot(), "harness/config/docs.yaml"),
        "utf8",
      ).replace(
        /^routes_outside_contract:.*$/m,
        'routes_outside_contract: ["POST /v1/hooks/{id}:receive"]',
      ),
      "backend/internal/hookin/hookin.go": go,
    });
    expect(
      messages(asGuide(entrance, config("package hookin\n// POST /v1/hooks/{id}:receive\n"))),
    ).toEqual([]);
    expect(messages(asGuide(entrance, config("package hookin\n")))).toHaveLength(1);
  });

  test("routes are not checked in a repository without an assembled contract", () => {
    const root = docsRepo({ "docs/guides/api.md": `${front()}# G\n\`GET /v1/anything\`\n` });
    expect(messages(root)).toEqual([]);
  });

  test("a name written next to a file must be in that file; names next to nothing are not checked", () => {
    const found = messages(
      repo("`other.ts`의 `impactOf` and `gone`(`impact.ts`) and plain `lastVerified`."),
    );
    expect(found).toHaveLength(2);
    expect(found.filter((m) => m.includes("impactOf"))).toHaveLength(1);
    expect(found.filter((m) => m.includes("`gone`"))).toHaveLength(1);
  });

  test("a missing ADR or REQ fails unless the line says it is being made", () => {
    const root = repo("ADR-0999 and REQ-999.\nADR-0998 (만드는 중).", {
      "docs/product-specs/requirements.md": `${front()}| REQ-001 | x |\n`,
      "docs/index.md": `${front()}[g](guide.md) [r](product-specs/requirements.md)\n`,
    });
    expect(messages(root)).toEqual([
      "ADR-0999 does not exist",
      "REQ-999 is not in the requirements",
    ]);
  });

  test("a missing four-digit REQ fails, and an id is not found inside a longer one", () => {
    const root = repo("REQ-1002 and REQ-1999 and REQ-100.", {
      "docs/product-specs/requirements.md": `${front()}| REQ-1002 | x |\n| REQ-1000 | x |\n`,
      "docs/index.md": `${front()}[g](guide.md) [r](product-specs/requirements.md)\n`,
    });
    expect(messages(root)).toEqual([
      "REQ-1999 is not in the requirements",
      "REQ-100 is not in the requirements",
    ]);
  });

  test("ADR bodies are not scanned", () => {
    const root = repo("fine", {
      [`${ADR_DIR}/0001-x.md`]: adr({}, "# D\n`PRAXIUM_GONE` ADR-0999\n"),
      "docs/index.md": `${front()}[g](guide.md) [d](design-docs/adr/)\n`,
    });
    expect(messages(root)).toEqual([]);
  });
});
