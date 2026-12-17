import { describe, expect, it } from "vitest";
import { FILES_PER_BARREL, generateOperationFiles, OPERATIONS_PER_FILE } from "./operations";
import type { OpenApiDocument } from "./spec";

describe("[REQ-276] the operation names are listed over several files", () => {
  const count = OPERATIONS_PER_FILE * FILES_PER_BARREL + 2;
  const id = (i: number): string => `listThing${String(i).padStart(3, "0")}`;
  const doc: OpenApiDocument = {
    paths: Object.fromEntries(
      Array.from({ length: count }, (_, i) => [
        `/v1/things${i}`,
        { get: { operationId: id(i), responses: {} } },
      ]),
    ),
  };

  it("lists the first files in operations.ts and the rest in a second list", () => {
    const files = generateOperationFiles(doc);
    expect(Object.keys(files)).toContain("operations-names-02.ts");
    const first = files["operations.ts"] as string;
    const second = files["operations-names-02.ts"] as string;
    expect(first).toContain(id(0));
    expect(first).not.toContain(id(count - 1));
    expect(second).toContain(id(count - 1));
    expect(second).not.toContain(id(0));
    const everyName = `${first}\n${second}`;
    for (let i = 0; i < count; i++) expect(everyName).toContain(id(i));
  });
});
