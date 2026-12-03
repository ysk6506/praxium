/** Running the Go toolchain for the Go checks (ADR-0019). Go is required to work on the backend, so it is used. */
import { spawnSync } from "node:child_process";

export interface GoResult {
  /** The program ran and exited with status 0. */
  readonly ok: boolean;
  /** The program is not installed. */
  readonly missing: boolean;
  /** The program was stopped at the time limit; `stdout` and `stderr` hold what it wrote until then (ADR-0158). */
  readonly timedOut: boolean;
  readonly stdout: string;
  readonly stderr: string;
}

/**
 * The toolchain runs as installed: no download of another Go version, no workspace file, no module edits. A change
 * to the module's files is the author's decision, never a side effect of a check.
 */
const ENV = { GOTOOLCHAIN: "local", GOWORK: "off", GOFLAGS: "-mod=readonly" };

/**
 * How long one run of a Go tool may take before it is stopped (ADR-0165: 15 minutes, because the same commit takes 390 s
 * on one CI runner and more than 600 s on another).
 */
export const TOOL_TIME_LIMIT_MS = 15 * 60 * 1000;

/** `limitMs` is the time limit; every check uses TOOL_TIME_LIMIT_MS, a meta-test a shorter one. */
export function runTool(
  cwd: string,
  program: string,
  args: readonly string[],
  limitMs: number = TOOL_TIME_LIMIT_MS,
): GoResult {
  const result = spawnSync(program, [...args], {
    cwd,
    encoding: "utf8",
    env: { ...process.env, ...ENV },
    maxBuffer: 64 * 1024 * 1024,
    timeout: limitMs,
  });
  const code = (result.error as NodeJS.ErrnoException | undefined)?.code;
  return {
    ok: result.status === 0 && !result.error,
    missing: code === "ENOENT",
    timedOut: code === "ETIMEDOUT",
    stdout: result.stdout ?? "",
    stderr: result.stderr ?? result.error?.message ?? "",
  };
}

/** `gofmt` sits next to `go`; when it is not on the PATH, ask `go env GOROOT` for the folder. */
export function runGofmt(cwd: string, args: readonly string[]): GoResult {
  const direct = runTool(cwd, "gofmt", args);
  if (!direct.missing) return direct;
  const goroot = runTool(cwd, "go", ["env", "GOROOT"]);
  return goroot.ok ? runTool(cwd, `${goroot.stdout.trim()}/bin/gofmt`, args) : direct;
}

/** The last lines of a tool's output, for a message an agent can act on. */
export function tail(text: string, lines = 12): string {
  return text.trim().split("\n").slice(-lines).join("\n");
}

/** At most this many lines of failures go into a message; the rest is counted in one line (ADR-0147). */
export const FAILURE_LINE_LIMIT = 60;
/** Lines from the end of the output that follow the failures. */
export const FAILURE_TAIL_LINES = 5;
/** Lines from the end of the output when no failure line is found: the message of before ADR-0147. */
export const FALLBACK_TAIL_LINES = 15;
/** A longer line is cut, so a huge or secret-bearing line of output never goes out whole. */
export const MESSAGE_LINE_CHARS = 500;

const indentOf = (line: string): number => line.length - line.trimStart().length;
const blank = (line: string): boolean => line.trim() === "";
/** A line that starts the next thing `go test` reports, which ends the errors of a package that did not build. */
const HEADER = /^(ok |FAIL|\? |# |--- |panic: )/;

/**
 * Where a group of failure lines starts and which of the next lines belong to it: a failed test and the lines it
 * logged (indented under it, with failed subtests); the line naming a failed package; a panic with the indented lines
 * after it (for a time-out, the tests that were running); a package that did not build, with its errors.
 */
const GROUPS: ReadonlyArray<{
  readonly starts: RegExp;
  readonly keeps: (line: string, head: string) => boolean;
}> = [
  {
    starts: /^\s*--- FAIL: /,
    keeps: (line, head) => !blank(line) && indentOf(line) > indentOf(head),
  },
  { starts: /^FAIL\t/, keeps: () => false },
  { starts: /^panic: /, keeps: (line) => !blank(line) && indentOf(line) > 0 },
  { starts: /^# \S/, keeps: (line) => !blank(line) && !HEADER.test(line) },
];

/** The failure lines of `go test` output, in the order they came. */
function pickFailures(lines: readonly string[]): string[] {
  const picked: string[] = [];
  let at = 0;
  while (at < lines.length) {
    const head = lines[at] as string;
    const group = GROUPS.find((g) => g.starts.test(head));
    at++;
    if (!group) continue;
    picked.push(head);
    while (at < lines.length && group.keeps(lines[at] as string, head)) {
      picked.push(lines[at] as string);
      at++;
    }
  }
  return picked;
}

/** A line cut at MESSAGE_LINE_CHARS characters (code points, so no character is split in two). */
function clip(line: string): string {
  const chars = Array.from(line);
  if (chars.length <= MESSAGE_LINE_CHARS) return line;
  return `${chars.slice(0, MESSAGE_LINE_CHARS).join("")}… (${chars.length - MESSAGE_LINE_CHARS} more characters)`;
}

/**
 * What a message says about a failed `go test` (ADR-0147): the failed tests with what they logged, the failed
 * packages, panics (with the tests that were running at a time-out) and build errors, in the order they came, at most
 * FAILURE_LINE_LIMIT of them, then the last FAILURE_TAIL_LINES lines of the output. Without any failure line it is the
 * last FALLBACK_TAIL_LINES lines. Every line is cut at MESSAGE_LINE_CHARS characters. The message only; whether the
 * run failed is the exit status, never this text.
 */
export function failureLines(output: string): string {
  const text = output.replace(/\r\n?/g, "\n");
  const failures = pickFailures(text.split("\n"));
  if (failures.length === 0)
    return tail(text, FALLBACK_TAIL_LINES).split("\n").map(clip).join("\n");
  const shown = failures.slice(0, FAILURE_LINE_LIMIT);
  const more = failures.length - shown.length;
  return [
    ...shown,
    ...(more > 0 ? [`(${more} more lines of failures)`] : []),
    "last lines of the output:",
    ...tail(text, FAILURE_TAIL_LINES).split("\n"),
  ]
    .map(clip)
    .join("\n");
}
