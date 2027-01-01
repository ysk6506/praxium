/**
 * DOC094 (ADR-0180): what a document names must exist. Only forms that cannot be mistaken for prose are checked:
 * PRAXIUM_ environment variables, `pnpm <script>`, `METHOD /v1/...` routes (the paths of the assembled contract), rule codes, a source file plus a
 * camelCase name on one line, and ADR-NNNN / REQ-NNN references. ADRs are sealed and are not scanned.
 */
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { type Violation, violation } from "../common";
import { listFiles } from "../files";
import { type JsonObject, operationsOf } from "./api-json";
import { harnessText } from "./doc-adr";
import { requirementFiles } from "./requirement-files";

const BUILTIN = new Set([
  "install",
  "i",
  "add",
  "remove",
  "update",
  "up",
  "run",
  "exec",
  "dlx",
  "tsx",
  "vitest",
  "playwright",
  "biome",
  "tsc",
  "store",
  "rebuild",
  "approve-builds",
  "create",
  "init",
  "outdated",
  "list",
  "ls",
  "why",
  "prune",
  "dedupe",
  "test",
  "start",
  "build",
  "audit",
  "link",
  "unlink",
  "publish",
  "pack",
  "env",
  "config",
  "fetch",
  "import",
  "patch",
  "root",
  "bin",
]);
const ENV_RE = /\bPRAXIUM_[A-Z0-9_]*[A-Z0-9]\b/g;
const ROUTE_RE = /\b(GET|POST|PUT|PATCH|DELETE) (\/v1\/[A-Za-z0-9_\-/:{}.]*[A-Za-z0-9_}])/g;
const CODE_RE = /^[A-Z]{2,6}\d{3}$/;
/** `name`(`file.ts`) and `file.ts`의 `name`: a name written right next to the one file it lives in. */
const NAME_THEN_FILE = /`([A-Za-z_]\w*)(?:\([^`]*\))?`\s*\(`([\w./-]+\.tsx?)`\)/g;
const FILE_THEN_NAME =
  /`([\w./-]+\.tsx?)`(?:의|에서|안의|의 함수|의 타입)?\s*`([A-Za-z_]\w*)(?:\([^`]*\))?`/g;
const PENDING_RE = /만드는 중|예정|제안/;
const INLINE_RE = /`([^`\n]+)`/g;

/** Lines outside fenced code blocks, with their 1-based line numbers. */
export function proseLines(body: string, firstLine: number): Array<[number, string]> {
  const out: Array<[number, string]> = [];
  let fenced = false;
  body.split("\n").forEach((line, offset) => {
    if (line.trimStart().startsWith("```")) {
      fenced = !fenced;
      return;
    }
    if (!fenced) out.push([firstLine + offset, line]);
  });
  return out;
}

/** The path of a route without its parameter names: `{kg}` and `/:kg` are both `{}`; a `:verb` after a name stays. */
export const routeShape = (route: string): string =>
  route
    .replace(/\$\{[^}]*\}/g, "{}")
    .replace(/[?#].*$/, "")
    .replace(/\{[^}]*\}/g, "{}")
    .replace(/\/:\w+/g, "/{}")
    .replace(/\/$/, "");

/** The assembled contract: the one document the paths of the API are read from (harness/config/api-contract.yaml names it too). */
const OPENAPI = "backend/internal/contract/openapi/openapi.json";

/** `METHOD path` of every operation of the assembled contract; nothing when the repository has none. */
export function contractRoutes(root: string): string[] {
  const file = path.join(root, OPENAPI);
  if (!existsSync(file)) return [];
  const doc = JSON.parse(readFileSync(file, "utf8")) as JsonObject;
  return operationsOf(doc).map((op) => `${op.method} ${routeShape(op.path)}`);
}

/** What the repository can prove, read once per run and only as far as a document needs it. */
export class ClaimContext {
  private memo = new Map<string, unknown>();
  constructor(
    private readonly root: string,
    private readonly adrDir: string,
    private readonly routeDocs: readonly string[] = [],
    private readonly outside: readonly string[] = [],
  ) {}

  /** Whether the routes a document names are checked against the contract. */
  checksRoutes = (file: string): boolean =>
    this.routeDocs.some((entry) => (entry.endsWith("/") ? file.startsWith(entry) : file === entry));

  private once<T>(key: string, make: () => T): T {
    if (!this.memo.has(key)) this.memo.set(key, make());
    return this.memo.get(key) as T;
  }

  read(file: string): string {
    return this.once(`read:${file}`, () => readFileSync(path.join(this.root, file), "utf8"));
  }
  code = (): string => harnessText(this.root);
  /** Rule codes the harness defines: written as "CODE" or as [CODE] in its sources. */
  codes = (): Set<string> =>
    this.once(
      "codes",
      () =>
        new Set(
          [...this.code().matchAll(/["[]([A-Z]{2,6}\d{3})["\]]/g)].map((m) => m[1] as string),
        ),
    );
  envText = (): string =>
    this.once("env", () =>
      listFiles(
        this.root,
        ["packages", "apps", "backend", "deploy", ".github", "scripts", "tests", "harness"],
        (n) => /\.(tsx?|go|mjs|js|json|ya?ml|sh|env|example)$/.test(n),
      )
        .map((f) => this.read(f))
        .join("\n"),
    );
  scripts = (): Set<string> =>
    this.once("scripts", () => {
      const names = new Set<string>();
      for (const f of listFiles(this.root, ["."], (n) => n === "package.json")) {
        const scripts = (JSON.parse(this.read(f)) as { scripts?: Record<string, string> }).scripts;
        for (const key of Object.keys(scripts ?? {})) names.add(key);
      }
      return names;
    });
  routes = (): Set<string> =>
    this.once("routes", () => new Set([...contractRoutes(this.root), ...this.outsideRoutes()]));
  /** Routes the config says the server answers outside the contract, kept while the Go code still has their path. */
  outsideRoutes = (): string[] =>
    this.once("outside", () => {
      if (this.outside.length === 0) return [];
      const code = listFiles(
        this.root,
        ["backend"],
        (n) => /\.go$/.test(n) && !/_test\.go$/.test(n),
      )
        .map((f) => this.read(f))
        .join("\n");
      return this.outside
        .filter((route) => code.includes(route.slice(route.indexOf(" ") + 1)))
        .map(
          (route) => `${route.split(" ")[0]} ${routeShape(route.slice(route.indexOf(" ") + 1))}`,
        );
    });
  hasRoutes = (): boolean => this.routes().size > 0;
  sources = (): string[] =>
    this.once("sources", () =>
      listFiles(this.root, ["packages", "apps", "harness", "tests"], (n) => /\.tsx?$/.test(n)),
    );
  adrNumbers = (): Set<string> =>
    this.once(
      "adrs",
      () =>
        new Set(
          listFiles(this.root, [this.adrDir], (n) => n.endsWith(".md")).map(
            (f) => /(\d{4})-/.exec(path.posix.basename(f))?.[1] ?? "",
          ),
        ),
    );
  reqText = (): string =>
    this.once("req", () =>
      requirementFiles(this.root)
        .map((file) => this.read(file))
        .join("\n"),
    );
  /** The one source file a token names, or null when it is not a file or is ambiguous. */
  resolve(token: string): string | null {
    if (token.includes("/")) return existsSync(path.join(this.root, token)) ? token : null;
    const hits = this.sources().filter((f) => f.endsWith(`/${token}`));
    return hits.length === 1 ? (hits[0] as string) : null;
  }
}

function bad(file: string, line: number, problem: string, fix: string): Violation {
  return violation("DOC094", file, line, problem, fix);
}

function inlineTokens(text: string): string[] {
  return [...text.matchAll(INLINE_RE)].map((m) => (m[1] as string).trim());
}

function pnpmScripts(token: string): string[] {
  const out: string[] = [];
  for (const m of token.matchAll(/\bpnpm\s+(?:run\s+)?([a-z][\w:.-]*)/g)) {
    const name = m[1] as string;
    if (token.includes("pnpm run ") || !BUILTIN.has(name)) out.push(name);
  }
  return out;
}

function checkEnv(ctx: ClaimContext, file: string, line: number, text: string): Violation[] {
  return [...new Set(text.match(ENV_RE) ?? [])]
    .filter((env) => !ctx.envText().includes(env))
    .map((env) =>
      bad(
        file,
        line,
        `environment variable ${env} is not used by any code or config`,
        "Use the name the code reads, or remove the sentence.",
      ),
    );
}

function checkToken(ctx: ClaimContext, file: string, line: number, token: string): Violation[] {
  const out: Violation[] = [];
  const scripts = token.startsWith("pnpm ") ? pnpmScripts(token) : [];
  for (const script of scripts.filter((name) => !ctx.scripts().has(name)))
    out.push(
      bad(
        file,
        line,
        `\`pnpm ${script}\`: no package.json defines a script '${script}'`,
        "Use a script that exists (see the scripts in package.json) or remove the command.",
      ),
    );
  if (CODE_RE.test(token) && !ctx.codes().has(token))
    out.push(
      bad(
        file,
        line,
        `rule code ${token} is not defined by any harness check`,
        "Use a code that exists in harness/src/checks, or remove it.",
      ),
    );
  return out;
}

/** A contract route matches a path of a document when every part is equal or is a parameter (`{}`) of the contract: examples write `main` for `{kg}`. */
function routeKnown(ctx: ClaimContext, method: string, shape: string): boolean {
  return [...ctx.routes()].some((route) => {
    const [m, path = ""] = route.split(" ");
    if (m !== method) return false;
    const pattern = path
      .split("{}")
      .map((part) => part.replace(/[.*+?^$()|[\]\\]/g, "\\$&"))
      .join("[^/:]+");
    return new RegExp(`^${pattern}$`).test(shape);
  });
}

function checkRoutes(ctx: ClaimContext, file: string, line: number, text: string): Violation[] {
  if (!ctx.checksRoutes(file) || !ctx.hasRoutes()) return [];
  return [...text.matchAll(ROUTE_RE)]
    .filter((m) => !routeKnown(ctx, m[1] as string, routeShape(m[2] as string)))
    .map((m) =>
      bad(
        file,
        line,
        `route ${m[1]} ${m[2]} is not in the assembled contract`,
        `Use a method and path that ${OPENAPI} has, or remove it.`,
      ),
    );
}

function checkLine(ctx: ClaimContext, file: string, line: number, text: string): Violation[] {
  return [
    ...checkEnv(ctx, file, line, text),
    ...inlineTokens(text).flatMap((token) => checkToken(ctx, file, line, token)),
    ...checkRoutes(ctx, file, line, text),
    ...checkSymbols(ctx, file, line, text),
  ];
}

function checkSymbols(ctx: ClaimContext, file: string, line: number, text: string): Violation[] {
  const pairs: Array<[string, string]> = [
    ...[...text.matchAll(NAME_THEN_FILE)].map((m) => [m[1], m[2]] as [string, string]),
    ...[...text.matchAll(FILE_THEN_NAME)].map((m) => [m[2], m[1]] as [string, string]),
  ];
  const out: Violation[] = [];
  for (const [name, token] of pairs) {
    const resolved = ctx.resolve(token);
    if (resolved !== null && !new RegExp(`\\b${name}\\b`).test(ctx.read(resolved)))
      out.push(
        bad(
          file,
          line,
          `\`${name}\` is written next to ${resolved}, but that file has no such name`,
          "Use the name the file defines now, or point at the file that has it.",
        ),
      );
  }
  return out;
}

function checkRefs(ctx: ClaimContext, file: string, line: number, text: string): Violation[] {
  const out: Violation[] = [];
  for (const m of text.matchAll(/\bADR-(\d{4})\b/g)) {
    if (!ctx.adrNumbers().has(m[1] as string) && !PENDING_RE.test(text))
      out.push(
        bad(
          file,
          line,
          `${m[0]} does not exist`,
          "Use the number of an existing ADR. For a decision not merged yet, say so on the same line (만드는 중 or 예정).",
        ),
      );
  }
  if (ctx.reqText() !== "") {
    for (const m of text.matchAll(/\bREQ-\d{3,}\b/g)) {
      if (!new RegExp(`\\b${m[0]}\\b`).test(ctx.reqText()))
        out.push(
          bad(file, line, `${m[0]} is not in the requirements`, "Use an existing REQ number."),
        );
    }
  }
  return out;
}

export function checkClaims(
  ctx: ClaimContext,
  file: string,
  body: string,
  firstLine: number,
): Violation[] {
  return proseLines(body, firstLine).flatMap(([line, text]) => [
    ...checkLine(ctx, file, line, text),
    ...checkRefs(ctx, file, line, text),
  ]);
}
