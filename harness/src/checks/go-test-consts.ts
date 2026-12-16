/**
 * Names that are constants, for the Go test rules (GOTEST004, TD-0015): `const want = 3` followed by `if got != want` is an assertion
 * decided by constants when `got` is a constant too. A constant is a name declared with `const` whose value is made only of literals,
 * operators and other such constants, at the top of a test file of the package (any `_test.go` file of the same folder) or inside the
 * test function. A constant of the code under test is not one of them: comparing it pins its value. A name the
 * function declares again (`:=`, `var`, a parameter) is not read as a constant.
 */
import type { GoFile } from "./go-config";
import { declsOf } from "./go-decls";
import { closeOf, type GoTok } from "./go-lex";

const CONSTANT_WORDS = new Set(["true", "false", "nil"]);
const CONSTANT_PUNCT = new Set("( ) + - * / % ! == != < > <= >= && || & | ^ << >>".split(" "));

const isPunct = (tok: GoTok | undefined, text: string): boolean =>
  tok?.kind === "punct" && tok.text === text;

/** A token that is a literal, a keyword value or an operator. */
export const isConstantToken = (t: GoTok): boolean =>
  t.kind === "number" ||
  t.kind === "string" ||
  t.kind === "raw" ||
  t.kind === "rune" ||
  (t.kind === "ident" && CONSTANT_WORDS.has(t.text)) ||
  (t.kind === "punct" && CONSTANT_PUNCT.has(t.text));

/** The keyword the declaration reader cuts off a top-level `const`, put back so the same reader of specs serves both. */
const CONST_WORD: GoTok = { kind: "ident", text: "const", line: 0, endLine: 0 };

interface ConstSpec {
  readonly names: readonly string[];
  readonly value: readonly GoTok[];
}

const OPENERS = new Set(["(", "[", "{"]);
const CLOSERS = new Set([")", "]", "}"]);

/** Whether a spec stops after `tok`: the next token is on a later line or is `;`, and no bracket is open. */
const stopsAfter = (tok: GoTok, next: GoTok | undefined, depth: number): boolean =>
  depth === 0 && (next === undefined || next.line > tok.endLine || isPunct(next, ";"));

/** The index after the spec that starts at `from`: it ends where a token begins a later line, or at `;`. */
function specEnd(toks: readonly GoTok[], from: number, stop: number): number {
  let depth = 0;
  for (let k = from; k < stop; k++) {
    const tok = toks[k] as GoTok;
    if (tok.kind === "punct" && OPENERS.has(tok.text)) depth++;
    if (tok.kind === "punct" && CLOSERS.has(tok.text)) depth--;
    if (stopsAfter(tok, toks[k + 1], depth)) return k + 1;
  }
  return stop;
}

/** `a, b int = 1, 2` as names and value tokens; undefined when the spec has no `=` (an `iota` repeat). */
function parseSpec(spec: readonly GoTok[]): ConstSpec | undefined {
  const names: string[] = [];
  let k = 0;
  while (spec[k]?.kind === "ident") {
    names.push((spec[k] as GoTok).text);
    if (!isPunct(spec[k + 1], ",")) {
      k++;
      break;
    }
    k += 2;
  }
  const eq = spec.findIndex((t, j) => j >= k && isPunct(t, "="));
  if (names.length === 0 || eq < 0) return undefined;
  return { names, value: spec.slice(eq + 1) };
}

/** The specs of the `const` declarations in `toks` (at any depth): one name list and value per spec. */
function constSpecs(toks: readonly GoTok[]): ConstSpec[] {
  const out: ConstSpec[] = [];
  toks.forEach((tok, k) => {
    if (tok.kind !== "ident" || tok.text !== "const") return;
    const found = toks[k + 1];
    if (isPunct(found, "(")) {
      const end = closeOf(toks, k + 1);
      for (let at = k + 2; at < (end < 0 ? toks.length : end); ) {
        const to = specEnd(toks, at, end < 0 ? toks.length : end);
        const spec = parseSpec(toks.slice(at, to).filter((t) => !isPunct(t, ";")));
        if (spec) out.push(spec);
        at = to;
      }
    } else {
      const spec = parseSpec(toks.slice(k + 1, specEnd(toks, k + 1, toks.length)));
      if (spec) out.push(spec);
    }
  });
  return out;
}

/** The names of the constants among `specs`, found by repeating until no more are: a value may use constants found earlier. */
export function constantNames(
  specs: readonly ConstSpec[],
  known: ReadonlySet<string>,
): Set<string> {
  const names = new Set(known);
  for (let again = true; again; ) {
    again = false;
    for (const spec of specs) {
      if (spec.names.every((n) => names.has(n))) continue;
      const constant = spec.value.every(
        (t) => isConstantToken(t) || (t.kind === "ident" && names.has(t.text)),
      );
      if (!constant) continue;
      for (const n of spec.names) names.add(n);
      again = true;
    }
  }
  return names;
}

/**
 * The constants of every package folder that its test files declare: folder -> names. A constant of the code under test is not read
 * as a literal: comparing it with a value pins it, and the test fails when someone changes it. A constant of a test file is the
 * test's own value, so a condition made only of those can never fail.
 */
export function packageConstants(files: readonly GoFile[]): Map<string, Set<string>> {
  const specsByDir = new Map<string, ConstSpec[]>();
  for (const file of files.filter((f) => f.isTest)) {
    const dir = file.path.slice(0, file.path.lastIndexOf("/") + 1);
    const top = declsOf(file.toks, file.code).filter((d) => d.kind === "const");
    const list = specsByDir.get(dir) ?? [];
    for (const decl of top) list.push(...constSpecs([CONST_WORD, ...decl.toks]));
    specsByDir.set(dir, list);
  }
  return new Map([...specsByDir].map(([dir, specs]) => [dir, constantNames(specs, new Set())]));
}

/** The identifiers just before `at`, walking back over a comma list (`a, b :=`, `for k, v := range`). */
function listBefore(toks: readonly GoTok[], at: number, names: Set<string>): void {
  for (let j = at - 1; j >= 0; j--) {
    const t = toks[j] as GoTok;
    if (t.kind === "ident") names.add(t.text);
    else if (!isPunct(t, ",")) break;
  }
}

/** Every identifier of a `var` declaration or of the parameters of a function literal that starts at `from`. */
function identsIn(toks: readonly GoTok[], from: number, to: number, names: Set<string>): void {
  for (const t of toks.slice(from, to)) if (t.kind === "ident") names.add(t.text);
}

/** Names the function declares itself (`x := ...`, `var x`, parameters of its literals, `range` variables): they hide a constant of the same name. */
function declaredNames(toks: readonly GoTok[]): Set<string> {
  const names = new Set<string>();
  toks.forEach((tok, k) => {
    if (isPunct(tok, ":=")) listBefore(toks, k, names);
    if (tok.kind !== "ident") return;
    if (tok.text === "range") listBefore(toks, k - 1, names);
    if (tok.text === "var") {
      const end = isPunct(toks[k + 1], "(") ? closeOf(toks, k + 1) : k + 1;
      identsIn(toks, k + 1, end < 0 ? toks.length : end + 1, names);
    }
    if (tok.text === "func" && isPunct(toks[k + 1], "(")) {
      identsIn(toks, k + 1, closeOf(toks, k + 1), names);
    }
  });
  return names;
}

/** Which names of a test function are constants: the package's and the function's own, less the ones the function declares again. */
export function constantsOfFunction(
  toks: readonly GoTok[],
  ofPackage: ReadonlySet<string>,
): ReadonlySet<string> {
  const local = constSpecs(toks);
  const localConsts = new Set(local.flatMap((s) => s.names));
  const names = constantNames(local, new Set([...ofPackage].filter((n) => !localConsts.has(n))));
  const hidden = declaredNames(toks);
  for (const name of hidden) if (!localConsts.has(name)) names.delete(name);
  return names;
}
