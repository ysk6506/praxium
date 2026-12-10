import { describe, expect, it } from "vitest";
import { generateOperations } from "./operations";
import type { OpenApiDocument } from "./spec";
import { CHUNKS_PER_BARREL, generateTypeFiles, SCHEMAS_PER_FILE, typeModules } from "./types";

describe("[REQ-276] the schema names are listed over several files", () => {
  const count = SCHEMAS_PER_FILE * CHUNKS_PER_BARREL + 2;
  const name = (i: number): string => `S${String(i).padStart(3, "0")}`;
  const doc: OpenApiDocument = {
    components: {
      schemas: Object.fromEntries(
        Array.from({ length: count }, (_, i) => [name(i), { type: "object" }]),
      ),
    },
    paths: {
      "/v1/things": {
        get: {
          operationId: "listThings",
          responses: {
            "200": {
              content: {
                "application/json": {
                  schema: { $ref: `#/components/schemas/${name(count - 1)}` },
                },
              },
            },
          },
        },
        post: {
          operationId: "makeThing",
          requestBody: {
            content: {
              "application/json": { schema: { $ref: `#/components/schemas/${name(0)}` } },
            },
          },
          responses: {},
        },
      },
    },
  };

  it("fills a list, starts the next one and never uses export *", () => {
    const files = generateTypeFiles(doc);
    const lists = Object.keys(files).filter((f) => !/^types-\d+\.ts$/.test(f));
    expect(lists.sort()).toEqual(["types-names-02.ts", "types.ts"]);
    expect(files["types.ts"]).toContain(name(0));
    expect(files["types.ts"]).not.toContain(name(count - 1));
    expect(files["types-names-02.ts"]).toContain(name(count - 1));
    for (const file of lists) expect(files[file]).not.toContain("export *");
  });

  it("says in which list every name is", () => {
    const modules = typeModules(doc);
    expect(modules.get(name(0))).toBe("./types");
    expect(modules.get(name(count - 1))).toBe("./types-names-02");
  });

  it("imports the schemas an operation uses from the list that has them", () => {
    const text = generateOperations(doc);
    expect(text).toContain(`import type { ${name(0)} } from "./types";`);
    expect(text).toContain(`import type { ${name(count - 1)} } from "./types-names-02";`);
  });
});
