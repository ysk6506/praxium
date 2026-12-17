/** One typed function per operation of the contract, and a table of what each operation is. */
import {
  compareText,
  type MediaContent,
  type OpenApiDocument,
  type OperationEntry,
  operationsOf,
  type Parameter,
  refName,
  resolveParameter,
  type Schema,
} from "./spec";
import { docComment, propertyKey, typeModules, typeOf } from "./types";

interface Field {
  readonly name: string;
  readonly required: boolean;
  readonly type: string;
  readonly description: string | undefined;
}

/** A deepObject parameter (`filter[a][equals]=x`) is free-form to the client; the contract lists what a route accepts. */
const isFreeForm = (schema: Schema | undefined): boolean =>
  schema?.type === "object" && schema.$ref === undefined;

function freeFormOr(schema: Schema | undefined, refs: Set<string>): string {
  if (!schema) return "unknown";
  return isFreeForm(schema) ? "QueryObject" : typeOf(schema, refs);
}

function fieldOf(parameter: Parameter, refs: Set<string>): Field {
  return {
    name: parameter.name ?? "",
    required: parameter.required === true || parameter.in === "path",
    type: freeFormOr(parameter.schema, refs),
    description: parameter.description,
  };
}

function group(fields: readonly Field[]): string {
  const lines = fields.map((f) => `${propertyKey(f.name)}${f.required ? "" : "?"}: ${f.type};`);
  return `{ ${lines.join(" ")} }`;
}

function jsonSchema(content: MediaContent | undefined): Schema | undefined {
  return content?.["application/json"]?.schema;
}

/** The schema of the body of the first 2xx answer that carries JSON, if any. */
function responseSchema(entry: OperationEntry, doc: OpenApiDocument): Schema | undefined {
  const responses = entry.operation.responses ?? {};
  for (const status of Object.keys(responses).sort(compareText)) {
    if (!status.startsWith("2")) continue;
    const response = responses[status];
    const target =
      response?.$ref !== undefined ? doc.components?.responses?.[refName(response.$ref)] : response;
    const schema = jsonSchema(target?.content);
    if (schema) return schema;
  }
  return undefined;
}

interface Shape {
  readonly path: readonly Field[];
  readonly query: readonly Field[];
  /** The header parameters of the contract (`Idempotency-Key`, `If-Match`, `If-None-Match`), by their header names. */
  readonly headers: readonly Field[];
  readonly body: string | undefined;
  readonly bodyRequired: boolean;
}

function shapeOf(entry: OperationEntry, doc: OpenApiDocument, refs: Set<string>): Shape {
  const parameters = (entry.operation.parameters ?? []).map((p) => resolveParameter(doc, p));
  const request = entry.operation.requestBody;
  const body = jsonSchema(request?.content);
  return {
    path: parameters.filter((p) => p.in === "path").map((p) => fieldOf(p, refs)),
    query: parameters.filter((p) => p.in === "query").map((p) => fieldOf(p, refs)),
    headers: parameters.filter((p) => p.in === "header").map((p) => fieldOf(p, refs)),
    body: body ? typeOf(body, refs) : undefined,
    bodyRequired: request?.required === true,
  };
}

function argsFields(shape: Shape): string[] {
  const fields: string[] = [];
  if (shape.path.length > 0) fields.push(`path: ${group(shape.path)};`);
  if (shape.query.length > 0) {
    fields.push(`query${shape.query.some((q) => q.required) ? "" : "?"}: ${group(shape.query)};`);
  }
  if (shape.headers.length > 0) {
    const required = shape.headers.some((h) => h.required);
    fields.push(`headers${required ? "" : "?"}: ${group(shape.headers)};`);
  }
  if (shape.body) fields.push(`body${shape.bodyRequired ? "" : "?"}: ${shape.body};`);
  return fields;
}

function pascal(name: string): string {
  return name.charAt(0).toUpperCase() + name.slice(1);
}

function requestSpec(entry: OperationEntry, shape: Shape): string {
  const spec = [`method: ${JSON.stringify(entry.method)}`, `path: ${JSON.stringify(entry.path)}`];
  if (shape.path.length > 0) spec.push("pathParams: args.path");
  if (shape.query.length > 0) spec.push("query: args.query");
  if (shape.headers.length > 0) spec.push("headers: args.headers");
  if (shape.body) spec.push("body: args.body");
  return spec.join(", ");
}

function operationCode(entry: OperationEntry, doc: OpenApiDocument, refs: Set<string>): string {
  const id = entry.operation.operationId ?? "";
  const shape = shapeOf(entry, doc, refs);
  const fields = argsFields(shape);
  const schema = responseSchema(entry, doc);
  const response = schema ? typeOf(schema, refs) : "void";
  const argsName = `${pascal(id)}Args`;
  const mustPass =
    shape.path.length > 0 ||
    shape.query.some((q) => q.required) ||
    shape.headers.some((h) => h.required) ||
    shape.bodyRequired;
  const comment = docComment(entry.operation.summary ?? entry.operation.description);
  const interfaceCode =
    fields.length > 0 ? `export interface ${argsName} { ${fields.join(" ")} }\n\n` : "";
  let parameter = "";
  if (fields.length > 0) parameter = `, args: ${argsName}${mustPass ? "" : " = {}"}`;
  return (
    `${interfaceCode}${comment}export const ${id} = (client: Requester${parameter}): Promise<${response}> =>\n` +
    `  client.request<${response}>({ ${requestSpec(entry, shape)} });\n`
  );
}

function tableEntry(entry: OperationEntry): string {
  const op = entry.operation;
  const roles = JSON.stringify(op["x-required-role"] ?? []);
  return `${op.operationId}: { method: ${JSON.stringify(entry.method)}, path: ${JSON.stringify(entry.path)}, safe: ${op["x-safe"] === true}, roles: ${roles} },`;
}

/** The body of `operations.ts`: one function (and its argument type) per operation. */
export function generateOperations(
  doc: OpenApiDocument,
  entries: readonly OperationEntry[] = operationsOf(doc),
): string {
  const refs = new Set<string>();
  const code = entries.map((entry) => operationCode(entry, doc, refs));
  const modules = typeModules(doc);
  const byModule = new Map<string, string[]>();
  for (const ref of [...refs].sort(compareText)) {
    const module = modules.get(ref) ?? "./types";
    byModule.set(module, [...(byModule.get(module) ?? []), ref]);
  }
  const imports = [...byModule].map(
    ([module, names]) => `import type { ${names.join(", ")} } from "${module}";`,
  );
  const body = code.join("\n");
  // a file of operations none of which takes a filter does not import its type (an unused import is a lint warning)
  const client = body.includes("QueryObject") ? "QueryObject, Requester" : "Requester";
  return [`import type { ${client} } from "../client";`, ...imports, "", body].join("\n");
}

/** How many operations one generated file holds: the files stay under the size limit however many there are. */
export const OPERATIONS_PER_FILE = 16;

const operationFileName = (index: number): string =>
  `operations-${String(index + 1).padStart(2, "0")}.ts`;

/**
 * How many operation files one name list (barrel) re-exports. Biome writes a list that does not fit one line one name
 * per line, so a single list of every name would pass the size limit of a file; the names are listed over several files.
 */
export const FILES_PER_BARREL = 8;

const barrelFileName = (barrel: number): string =>
  barrel === 0 ? "operations.ts" : `operations-names-${String(barrel + 1).padStart(2, "0")}.ts`;

/**
 * The operation files: `operations-01.ts`, `operations-02.ts`... hold the functions in order of operation id, and
 * `operations.ts` (then `operations-names-02.ts`...) re-exports every name, so callers import from a few places.
 */
export function generateOperationFiles(doc: OpenApiDocument): Record<string, string> {
  const entries = operationsOf(doc);
  const files: Record<string, string> = {};
  const barrels: string[][] = [];
  for (let i = 0; i * OPERATIONS_PER_FILE < entries.length; i++) {
    const body = generateOperations(
      doc,
      entries.slice(i * OPERATIONS_PER_FILE, (i + 1) * OPERATIONS_PER_FILE),
    );
    const own = operationFileName(i);
    files[own] = body;
    const names = (kind: string): string[] =>
      [...body.matchAll(new RegExp(`^export ${kind} (\\w+)`, "gm"))].map((m) => m[1] as string);
    const from = `from "./${own.replace(/\.ts$/, "")}";`;
    const at = Math.floor(i / FILES_PER_BARREL);
    barrels[at] ??= [];
    const barrel = barrels[at] as string[];
    barrel.push(`export { ${names("const").join(", ")} } ${from}`);
    const types = names("interface");
    if (types.length > 0) barrel.push(`export type { ${types.join(", ")} } ${from}`);
  }
  barrels.forEach((lines, barrel) => {
    files[barrelFileName(barrel)] = `${lines.join("\n")}\n`;
  });
  if (barrels.length === 0) files["operations.ts"] = "\n";
  return files;
}

/** How many operations one file of the table holds: the files stay under the size limit however many there are. */
export const TABLE_ENTRIES_PER_FILE = 64;

const tableFileName = (index: number): string =>
  `operation-table-${String(index + 1).padStart(2, "0")}.ts`;

/** The body of a table of operations: the method, path, safety and roles of every operation, by operation id. */
export function generateOperationTable(
  doc: OpenApiDocument,
  entries: readonly OperationEntry[] = operationsOf(doc),
  name = "operationTable",
): string {
  void doc;
  return `export const ${name} = {\n${entries.map(tableEntry).join("\n")}\n} as const;\n`;
}

/**
 * The table files: `operation-table-01.ts`, `operation-table-02.ts`... hold the entries in order of operation id, and
 * `operation-table.ts` joins them into the one `operationTable`, so callers import from one place.
 */
export function generateOperationTableFiles(doc: OpenApiDocument): Record<string, string> {
  const entries = operationsOf(doc);
  const files: Record<string, string> = {};
  const imports: string[] = [];
  const names: string[] = [];
  for (let i = 0; i * TABLE_ENTRIES_PER_FILE < entries.length; i++) {
    const name = `operationTable${String(i + 1).padStart(2, "0")}`;
    const own = tableFileName(i);
    files[own] = generateOperationTable(
      doc,
      entries.slice(i * TABLE_ENTRIES_PER_FILE, (i + 1) * TABLE_ENTRIES_PER_FILE),
      name,
    );
    imports.push(`import { ${name} } from "./${own.replace(/\.ts$/, "")}";`);
    names.push(`...${name}`);
  }
  files["operation-table.ts"] =
    `${imports.join("\n")}\n\nexport const operationTable = { ${names.join(", ")} } as const;\n`;
  return files;
}
