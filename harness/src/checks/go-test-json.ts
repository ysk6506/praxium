/**
 * Reading `go test -json` (ADR-0158). The events come as they happen, package by package and test by test, so a run
 * that is stopped at its time limit still says which packages and tests had started and how long the finished ones
 * took. Two readers are built from them:
 *
 * - the text `go test` prints without `-json` (each package in one piece, a failed test as `--- FAIL:` with what it
 *   logged indented under it), which `failureLines` (ADR-0147) reads unchanged;
 * - the times: the slowest packages and tests (GOTEST007, a note) and, at a time-out, what had not finished.
 *
 * Only the message and the note come from here. Whether the run failed is the exit status of `go test`.
 */

/** One line of `go test -json` (the fields the harness reads; `cmd/test2json` names them). */
export interface TestEvent {
  readonly Action: string;
  readonly Time?: string;
  readonly Package?: string;
  /** Build output carries the package as `ImportPath`, e.g. `example.test/app/m [example.test/app/m.test]`. */
  readonly ImportPath?: string;
  readonly Test?: string;
  readonly Elapsed?: number;
  readonly Output?: string;
}

export interface TestStream {
  readonly events: readonly TestEvent[];
  /** Lines that are not events (another program's text, or the last line cut off when the run was stopped). */
  readonly plain: readonly string[];
}

/** The note code of the Go test times. */
export const TIMES_CODE = "GOTEST007";
/** How many packages and tests the note names. */
export const SLOWEST_SHOWN = 5;

function eventOf(line: string): TestEvent | undefined {
  try {
    const value = JSON.parse(line) as unknown;
    if (typeof value !== "object" || value === null) return undefined;
    return typeof (value as TestEvent).Action === "string" ? (value as TestEvent) : undefined;
  } catch {
    return undefined;
  }
}

/** The events of `go test -json` output, in the order they came. */
export function readEvents(stdout: string): TestStream {
  const events: TestEvent[] = [];
  const plain: string[] = [];
  for (const line of stdout.replace(/\r\n?/g, "\n").split("\n")) {
    if (line.trim() === "") continue;
    const event = eventOf(line);
    if (event) events.push(event);
    else plain.push(line);
  }
  return { events, plain };
}

type Item = { readonly line: string } | { readonly test: TestNode };

interface TestNode {
  readonly name: string;
  readonly items: Item[];
  /** The `--- FAIL: …` line of the test, as `go test -json` gives it (not indented). */
  header?: string;
  result?: string;
  /**
   * When the test last began to run, at `run` or at `cont` after a pause (milliseconds; NaN when the event had no
   * time), undefined before it started.
   */
  started?: number;
  /** A parallel test that paused (`pause`) and has not continued: it waits for a free slot and is not running. */
  waiting?: boolean;
}

interface PackageBlock {
  readonly name: string;
  /** Build output of the package, before everything else (as it came). */
  readonly build: string[];
  readonly items: Item[];
  readonly tests: Map<string, TestNode>;
  /** The last line the package printed itself (its `ok`, `FAIL` or `?` line). */
  last?: string;
  result?: string;
  /** When the package started (milliseconds; NaN when its event had no time), undefined before it started. */
  started?: number;
}

const TERMINAL = new Set(["pass", "fail", "skip"]);
/** Lines `go test -json` adds around a test's own output; the `--- ` line is kept as the test's header. */
const FRAME = /^\s*(=== (RUN|PAUSE|CONT|NAME)\s|--- (PASS|FAIL|SKIP): )/;
const HEADER = /^\s*--- (PASS|FAIL|SKIP): /;

const linesOf = (output: string | undefined): string[] =>
  (output ?? "").replace(/\r\n?/g, "\n").replace(/\n$/, "").split("\n");
const timeOf = (event: TestEvent): number =>
  event.Time === undefined ? Number.NaN : Date.parse(event.Time);

/** The parent of a subtest: the longest test of the package whose name, then `/`, starts this one. */
function parentOf(block: PackageBlock, name: string): TestNode | undefined {
  for (let cut = name.lastIndexOf("/"); cut > 0; cut = name.lastIndexOf("/", cut - 1)) {
    const parent = block.tests.get(name.slice(0, cut));
    if (parent) return parent;
  }
  return undefined;
}

function testIn(block: PackageBlock, name: string): TestNode {
  const known = block.tests.get(name);
  if (known) return known;
  const node: TestNode = { name, items: [] };
  block.tests.set(name, node);
  (parentOf(block, name)?.items ?? block.items).push({ test: node });
  return node;
}

function addTestEvent(block: PackageBlock, event: TestEvent, name: string): void {
  const node = testIn(block, name);
  if (event.Action === "run" || event.Action === "cont") {
    node.started = timeOf(event);
    node.waiting = false;
  } else if (event.Action === "pause") node.waiting = true;
  else if (event.Action === "output") {
    for (const line of linesOf(event.Output)) {
      if (HEADER.test(line)) node.header = line.trimStart();
      else if (!FRAME.test(line)) node.items.push({ line });
    }
  } else if (TERMINAL.has(event.Action)) {
    node.result = event.Action;
  }
}

function addPackageEvent(block: PackageBlock, event: TestEvent): void {
  if (event.Action === "start") block.started = timeOf(event);
  else if (event.Action === "output") {
    for (const line of linesOf(event.Output)) {
      block.items.push({ line });
      block.last = line;
    }
  } else if (TERMINAL.has(event.Action)) {
    block.result = event.Action;
  }
}

/** Events gathered per package, in the order the packages first appear. */
function blocksOf(events: readonly TestEvent[]): Map<string, PackageBlock> {
  const blocks = new Map<string, PackageBlock>();
  const blockOf = (name: string): PackageBlock => {
    const known = blocks.get(name);
    if (known) return known;
    const block: PackageBlock = { name, build: [], items: [], tests: new Map() };
    blocks.set(name, block);
    return block;
  };
  for (const event of events) {
    if (event.Action === "build-output" && event.ImportPath) {
      blockOf(event.ImportPath.split(" ")[0] as string).build.push(...linesOf(event.Output));
    } else if (event.Package) {
      const block = blockOf(event.Package);
      if (event.Test) addTestEvent(block, event, event.Test);
      else addPackageEvent(block, event);
    }
  }
  return blocks;
}

/** A failed test and one that never finished are printed; a passed or skipped one is not (as without `-v`). */
const printed = (node: TestNode): boolean => node.result !== "pass" && node.result !== "skip";

/** A test as `go test` prints it: its header, then its lines and its printed subtests, 4 columns deeper per level. */
function renderTest(node: TestNode, depth: number, out: string[]): void {
  const pad = " ".repeat(4 * depth);
  if (node.header) out.push(pad + node.header);
  for (const item of node.items) {
    if ("line" in item) out.push(item.line.startsWith("    ") ? pad + item.line : item.line);
    else if (printed(item.test)) renderTest(item.test, depth + 1, out);
  }
}

function renderPackage(block: PackageBlock, out: string[]): void {
  out.push(...block.build);
  if (block.result === "pass" || block.result === "skip") {
    if (block.last !== undefined) out.push(block.last);
    return;
  }
  for (const item of block.items) {
    if ("line" in item) out.push(item.line);
    else if (printed(item.test)) renderTest(item.test, 0, out);
  }
}

/**
 * The package order `go test` prints in: the packages it was given by name first, in that order, then the rest by
 * import path (`./...` is sorted so). Compared by code unit, as Go sorts strings.
 */
function inPrintOrder(names: readonly string[], first: readonly string[]): string[] {
  const rank = (name: string): number => {
    const at = first.indexOf(name);
    return at < 0 ? first.length : at;
  };
  return [...names].sort((a, b) => rank(a) - rank(b) || (a < b ? -1 : a > b ? 1 : 0));
}

/**
 * The text `go test` prints without `-json`, from the events: each package in one piece, in print order; a passed
 * package as its last line only; a failed test as its `--- FAIL:` line with its own lines and failed subtests indented
 * under it. Lines that were not events follow at the end. `first` is the import paths given to `go test` by name.
 */
export function outputText(stream: TestStream, first: readonly string[] = []): string {
  const blocks = blocksOf(stream.events);
  const out: string[] = [];
  for (const name of inPrintOrder([...blocks.keys()], first))
    renderPackage(blocks.get(name) as PackageBlock, out);
  out.push(...stream.plain);
  return out.join("\n");
}

/** A package name without the module prefix, as a person reads it in the backend folder. */
export function shortName(name: string, module: string): string {
  if (name === module) return ".";
  return name.startsWith(`${module}/`) ? name.slice(module.length + 1) : name;
}

const seconds = (value: number): string => `${value.toFixed(1)}초`;

function slowest(found: Array<[string, number]>): string {
  const top = found
    .sort(([a, x], [b, y]) => y - x || (a < b ? -1 : a > b ? 1 : 0))
    .slice(0, SLOWEST_SHOWN);
  return top.length === 0
    ? "없음"
    : top.map(([name, time]) => `${name} ${seconds(time)}`).join(", ");
}

/**
 * The slowest packages and top-level tests that finished in the events, as the text of the time notes: at most SLOWEST_SHOWN
 * of each, slowest first (ties by name).
 */
export function slowestOf(
  events: readonly TestEvent[],
  module: string,
): { readonly packages: string; readonly tests: string } {
  const packages: Array<[string, number]> = [];
  const tests: Array<[string, number]> = [];
  for (const event of events) {
    if (!event.Package || !TERMINAL.has(event.Action) || event.Elapsed === undefined) continue;
    const pkg = shortName(event.Package, module);
    if (!event.Test) packages.push([pkg, event.Elapsed]);
    else if (!event.Test.includes("/")) tests.push([`${pkg} ${event.Test}`, event.Elapsed]);
  }
  return { packages: slowest(packages), tests: slowest(tests) };
}

/**
 * The note on where the time went (GOTEST007), for a run that passed and for one that failed: the whole run, then the
 * SLOWEST_SHOWN packages and top-level tests that finished, slowest first (ties by name).
 */
export function timesNote(events: readonly TestEvent[], total: number, module: string): string {
  const top = slowestOf(events, module);
  return `NOTE coverage [${TIMES_CODE}] Go 테스트 ${seconds(total)}. 오래 걸린 패키지: ${top.packages}. 오래 걸린 테스트: ${top.tests}.`;
}

/**
 * At a time-out: the packages that had started and not finished, with the time from their start to `endedAt`
 * (milliseconds); under each, the tests that were running, in the order they started, with the time since they last
 * began to run, then one line counting the parallel tests that were waiting for a free slot. At most `limit` lines;
 * what is left over is counted in one line.
 */
export function unfinishedLines(
  events: readonly TestEvent[],
  endedAt: number,
  module: string,
  limit: number,
): string[] {
  const since = (started: number | undefined): string =>
    started === undefined || Number.isNaN(started)
      ? ""
      : ` ${((endedAt - started) / 1000).toFixed(1)}s`;
  const out: string[] = [];
  for (const block of blocksOf(events).values()) {
    if (block.result !== undefined || block.started === undefined) continue;
    out.push(`${shortName(block.name, module)}${since(block.started)}`);
    const open = [...block.tests.values()].filter((node) => node.result === undefined);
    for (const node of open.filter((n) => !n.waiting))
      out.push(`    ${node.name}${since(node.started)}`);
    const waiting = open.filter((n) => n.waiting).length;
    if (waiting > 0) out.push(`    (${waiting} parallel tests waiting for a free slot)`);
  }
  if (out.length <= limit) return out;
  return [...out.slice(0, limit), `(${out.length - limit} more lines not finished)`];
}
