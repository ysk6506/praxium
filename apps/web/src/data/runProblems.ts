/**
 * The problems of the records of a run's source, as the run screen shows them (ADR-0148 decision 10, ADR-0154,
 * ADR-0161). Pure functions: the words for a kind of problem, the kinds the filter offers, what the address keeps of
 * the list, the query of a page, the lines a page adds, the text of a line made safe to show, and the way an error
 * of the route is told. The reads are in `runProblemsHooks.ts`.
 *
 * The list is what the KG holds now for the source, not what the run wrote down: a run recomputes the problems of the
 * records it computed and leaves the others as they were (ADR-0128). The words say so.
 */
import type { QueryObject, RecordProblem } from "../api";
import type { ErrorView } from "./errors";
import { formatCount } from "./format";

/** How many lines the first read and each "more" asks for: well inside the server's limit of a page (1000). */
export const PROBLEM_PAGE_SIZE = 50;

/** The pair of the address that keeps the kind filter of the list. */
export const PROBLEM_KIND_PARAM = "problem_kind";

/** The kinds of problem in the order of the server's closed list, in the words of a person who mends a mapping. */
const KIND_NAMES: Readonly<Record<string, string>> = {
  unreadable_line: "읽을 수 없는 줄",
  duplicate_key: "중복된 키",
  shape_changed: "데이터셋의 모양이 다름",
  incomplete_capture: "불완전하게 받음",
  invalid_value: "값이 올바르지 않음",
  missing_identity: "식별 키가 없음",
  value_without_object: "객체가 없는 값",
  source_conflict: "소스 사이의 값 충돌",
  identity_conflict: "식별자 충돌",
  link_target_missing: "링크 대상이 없음",
  link_target_ambiguous: "링크 대상이 여럿임",
  cardinality: "링크 수 제한을 어김",
  undeclared_column: "선언하지 않은 컬럼",
  cell_error: "셀 오류",
  formula_without_value: "값이 없는 수식",
  context_parent_missing: "상위 객체가 없음",
  missing_name: "이름이 없음",
};

const KIND_ORDER: readonly string[] = Object.keys(KIND_NAMES);

/** What a kind of problem is called on the screen; a kind this table does not know is shown as it came. */
export const problemKindName = (kind: string): string =>
  Object.hasOwn(KIND_NAMES, kind) ? (KIND_NAMES[kind] ?? kind) : kind;

export interface ProblemKindOption {
  /** The kind as the server names it: what the filter sends. */
  readonly code: string;
  readonly label: string;
}

/**
 * The kinds the filter offers: those the report of the run counted, with their counts. A kind with no problem is not
 * offered. The kinds the table knows come in the server's order, then the others in the order they came. A kind the
 * address holds that the report did not count is kept (a shared link must show what it filters by).
 */
export function problemKindOptions(
  counts: readonly { readonly code: string; readonly count: number }[],
  current: string | undefined,
): ProblemKindOption[] {
  const sums = new Map<string, number>();
  for (const { code, count } of counts) {
    if (Number.isFinite(count) && count > 0) sums.set(code, (sums.get(code) ?? 0) + count);
  }
  const known = KIND_ORDER.filter((code) => sums.has(code));
  const others = [...sums.keys()].filter((code) => !KIND_ORDER.includes(code));
  const options = [...known, ...others].map((code) => ({
    code,
    label: `${problemKindName(code)} (${formatCount(sums.get(code) ?? 0)}건)`,
  }));
  if (current !== undefined && !sums.has(current)) {
    options.push({ code: current, label: problemKindName(current) });
  }
  return options;
}

/** The kind the address filters by; nothing when the address names none. */
export function readProblemKind(params: URLSearchParams): string | undefined {
  const kind = params.get(PROBLEM_KIND_PARAM)?.trim();
  return kind === undefined || kind === "" ? undefined : kind;
}

/** The pair of the address for a filter; no filter writes no pair. */
export const problemKindParams = (
  kind: string | undefined,
): Record<string, string | undefined> => ({
  [PROBLEM_KIND_PARAM]: kind,
});

/** The query of one page of the problems: the kind filter, the size, and where the page starts. */
export function problemQuery(
  kind: string | undefined,
  page: { readonly limit: number; readonly cursor?: string | undefined },
): QueryObject {
  return {
    limit: page.limit,
    cursor: page.cursor,
    ...(kind === undefined ? {} : { filter: { kind: { equals: kind } } }),
  };
}

/** What makes one line one line: the five fields of the server's order. Two lines the same in all five are one. */
export const problemLineKey = (line: RecordProblem): string =>
  JSON.stringify([line.dataset, line.key, line.field, line.kind, line.reason]);

/**
 * The lines a page adds to the lines shown: those not shown yet. A cursor is a place in the order, not a moment, so a
 * run that changes the problems between two pages can make the next page repeat a line; it is shown once.
 */
export function newProblems(
  shown: readonly RecordProblem[],
  page: readonly RecordProblem[],
): RecordProblem[] {
  const seen = new Set(shown.map(problemLineKey));
  const added: RecordProblem[] = [];
  for (const line of page) {
    const key = problemLineKey(line);
    if (seen.has(key)) continue;
    seen.add(key);
    added.push(line);
  }
  return added;
}

/** All the lines of the pages read, in the order they came, each once. One pass, so a long list stays cheap to rebuild. */
export function collectProblems(
  pages: readonly (readonly RecordProblem[])[],
): readonly RecordProblem[] {
  const seen = new Set<string>();
  const all: RecordProblem[] = [];
  for (const page of pages) {
    for (const line of page) {
      const key = problemLineKey(line);
      if (seen.has(key)) continue;
      seen.add(key);
      all.push(line);
    }
  }
  return all;
}

/** Whether a code point is one a person cannot see or one that changes how text is drawn (controls, bidirectional marks). */
const isHidden = (code: number): boolean =>
  code <= 0x1f ||
  (code >= 0x7f && code <= 0x9f) ||
  code === 0xad ||
  (code >= 0x200b && code <= 0x200f) ||
  (code >= 0x2028 && code <= 0x202e) ||
  (code >= 0x2060 && code <= 0x206f) ||
  code === 0xfeff;

const ESCAPES: Readonly<Record<number, string>> = { 9: "\\t", 10: "\\n", 13: "\\r" };

/**
 * A text of the source made safe to show: a character a person cannot see, or one that turns the text around, is
 * written as an escape (`\n`, `\u001b`, `‮`), so a key with a line break in it shows where. The screen draws
 * the result as text, never as markup.
 */
export function visibleText(text: string): string {
  let out = "";
  for (const char of text) {
    const code = char.codePointAt(0) ?? 0;
    out += isHidden(code) ? (ESCAPES[code] ?? `\\u${code.toString(16).padStart(4, "0")}`) : char;
  }
  return out;
}

/** The longest text a line shows before it is folded, by field. The whole text is one press away. */
export const FOLD_LIMITS = { dataset: 60, key: 80, field: 60, reason: 160 } as const;

export interface Folded {
  readonly text: string;
  /** Whether the text was cut: it has more than the limit. */
  readonly folded: boolean;
}

/** The first `limit` characters of a text, and whether there was more. A pair of a surrogate is not split. */
export function foldText(text: string, limit: number): Folded {
  if (text.length <= limit) return { text, folded: false };
  const high = text.charCodeAt(limit - 1);
  const cut = high >= 0xd800 && high <= 0xdbff ? limit - 1 : limit;
  return { text: `${text.slice(0, cut)}…`, folded: true };
}

/** Whether any text of the line is longer than it is shown folded. */
export const hasFoldedText = (line: RecordProblem): boolean =>
  (Object.keys(FOLD_LIMITS) as (keyof typeof FOLD_LIMITS)[]).some(
    (field) => visibleText(line[field]).length > FOLD_LIMITS[field],
  );

/** What the section says about what it lists: the KG's problems now, not the run's record. */
export const PROBLEMS_NOTE =
  "지금 KG에 남아 있는 이 소스의 레코드 문제입니다. 이 실행 때의 기록이 아닙니다. 이 실행이 다시 계산한 레코드의 문제만 바뀌고, 다른 레코드의 문제는 이전 그대로 남아 있습니다. 키와 이유에는 소스의 값이 들어 있을 수 있습니다.";

/** What to add to the note when the run is not over, or when the source has a run newer than this one. */
export function problemsRunNotes(options: {
  readonly over: boolean;
  readonly newerRun: number | undefined;
}): string[] {
  const notes: string[] = [];
  if (!options.over) {
    notes.push(
      "이 실행은 아직 끝나지 않았습니다. 문제는 실행이 끝나기 전에 바뀌므로, 실행이 끝나면 이 목록을 한 번 다시 읽습니다.",
    );
  }
  if (options.newerRun !== undefined) {
    notes.push(
      `이 소스에는 더 새 실행(실행 ${options.newerRun})이 있어서, 이 목록은 이 실행 뒤에 바뀌었을 수 있습니다.`,
    );
  }
  return notes;
}

/** How many lines the list holds and shows, in a sentence; with a filter it names the kind. */
export function problemsSummary(options: {
  readonly total: number | null;
  readonly shown: number;
  readonly kind: string | undefined;
}): string {
  const { total, shown, kind } = options;
  const subject = kind === undefined ? "" : `‘${problemKindName(kind)}’ `;
  if (total === null) return `${subject}문제 ${formatCount(shown)}건을 보입니다.`;
  return `${subject}문제는 전체 ${formatCount(total)}건이고, ${formatCount(shown)}건을 보입니다.`;
}

/**
 * What a screen reader is told after "more" read a page: how many lines it added and how many are shown now. A page
 * that added nothing says so.
 */
export function problemsAnnouncement(added: number, shown: number): string {
  if (added <= 0) return "더 읽었지만 새로 더해진 줄이 없습니다.";
  return `${formatCount(added)}줄을 더 불러왔습니다. 지금 ${formatCount(shown)}줄을 보입니다.`;
}

/** What the end of the list says when the server did not give all of it, or the list changed while it was read. */
export function problemsEndNote(options: {
  readonly total: number | null;
  readonly shown: number;
  readonly truncated: boolean;
  readonly reason: string | null;
}): string | undefined {
  if (options.truncated) {
    return options.reason
      ? `서버가 이 목록을 끝까지 주지 않았습니다(이유: ${options.reason}).`
      : "서버가 이 목록을 끝까지 주지 않았습니다.";
  }
  if (options.total !== null && options.total !== options.shown) {
    return "읽는 사이에 문제가 바뀌어 전체 수와 보이는 수가 다릅니다. 다시 읽으면 지금의 목록을 볼 수 있습니다.";
  }
  return undefined;
}

/** What to do about an error of the list. */
export type ProblemsAction = "retry" | "clear-filter" | "settings" | "none";

export interface ProblemsFailure {
  readonly view: ErrorView;
  readonly action: ProblemsAction;
}

/** What the list was asking for, so an error can name it. */
export interface ProblemsAsk {
  readonly kg: string;
  readonly sourceId: string;
  readonly kind: string | undefined;
}

const textParam = (view: ErrorView, name: string): string | undefined => {
  const value = view.params?.[name];
  return typeof value === "string" && value !== "" ? value : undefined;
};

/** The roles an answer of 403 says are needed (`params.required`), or `read` when it does not say. */
function neededRoles(view: ErrorView): string {
  const required = view.params?.required;
  const roles = Array.isArray(required)
    ? required.filter((role): role is string => typeof role === "string" && role !== "")
    : [];
  return roles.length === 0 ? "read" : roles.join(" 또는 ");
}

const NOT_GIVEN: Pick<ErrorView, "title" | "message" | "hint"> = {
  title: "이 서버는 문제 목록을 주지 않습니다",
  message:
    "이 서버에는 레코드 문제를 읽는 경로가 없습니다. 실행의 다른 내용은 그대로 볼 수 있습니다.",
  hint: "서버를 새 버전으로 올리면 이 목록을 볼 수 있습니다.",
};

/**
 * An error of the list in the words of what was asked. A refusal for the role names the role the list needs (reading
 * the runs is not enough: the lines hold values of the source). A server that does not know the route says so, and the
 * rest of the screen stays. A KG or a source that is gone says which. An unknown kind in the address is mended by
 * clearing the filter. The other errors are told by their code (`errors.ts`) with a way to read again.
 */
export function describeProblemsError(error: ErrorView, ask: ProblemsAsk): ProblemsFailure {
  if (error.kind === "auth") return { view: error, action: "settings" };
  if (error.kind === "permission") {
    const roles = neededRoles(error);
    return {
      view: {
        ...error,
        title: "문제 목록을 볼 권한이 없습니다",
        message: `레코드 문제를 읽으려면 ${roles} 역할이 있어야 합니다. 문제에는 소스의 값이 들어 있어서, 실행을 볼 수 있어도 KG를 읽는 역할이 없으면 볼 수 없습니다.`,
        hint: `${roles} 역할이 있는 토큰으로 접속하십시오. 역할은 서버 관리자가 정합니다.`,
      },
      action: "none",
    };
  }
  if (error.code === "server.feature_disabled") {
    return { view: { ...error, ...NOT_GIVEN }, action: "none" };
  }
  if (error.kind === "notFound") return describeNotFound(error, ask);
  if (
    error.kind === "input" &&
    ask.kind !== undefined &&
    error.code !== "invalid_input.cursor_invalid"
  ) {
    return {
      view: {
        ...error,
        title: "이 종류의 문제를 찾을 수 없습니다",
        message: `서버가 문제 종류 ‘${visibleText(ask.kind)}’를 모릅니다. 주소에 남은 종류가 낡았을 수 있습니다.`,
        hint: "필터링을 지우면 모든 문제를 볼 수 있습니다.",
      },
      action: "clear-filter",
    };
  }
  return { view: error, action: "retry" };
}

function describeNotFound(error: ErrorView, ask: ProblemsAsk): ProblemsFailure {
  const resource = textParam(error, "resource");
  if (resource === "kg") {
    return {
      view: {
        ...error,
        title: "KG를 찾을 수 없습니다",
        message: `‘${visibleText(ask.kg)}’라는 KG가 없거나, 이 토큰으로는 볼 수 없습니다. KG가 지워졌을 수 있습니다.`,
        hint: "이 실행의 보고서와 안전장치의 이유는 그대로 볼 수 있습니다.",
      },
      action: "none",
    };
  }
  if (resource === "source") {
    return {
      view: {
        ...error,
        title: "소스를 찾을 수 없습니다",
        message: `‘${visibleText(ask.sourceId)}’라는 소스가 정의에도 KG에도 없습니다.`,
        hint: "정의에서 소스가 지워졌고 KG에도 남은 레코드가 없으면 이 목록은 볼 수 없습니다.",
      },
      action: "none",
    };
  }
  // A route the server does not know answers not found without naming a KG or a source: an older server.
  return { view: { ...error, ...NOT_GIVEN }, action: "none" };
}

/** Why the list cannot be read at all: the run names no KG or no source. */
export function problemsUnreadableReason(run: {
  readonly kg: string;
  readonly source_id: string;
}): string | undefined {
  if (run.kg.trim() === "") {
    return "이 실행에는 KG가 적혀 있지 않아 문제 목록을 읽을 수 없습니다.";
  }
  if (run.source_id.trim() === "") {
    return "이 실행에는 소스가 적혀 있지 않아 문제 목록을 읽을 수 없습니다.";
  }
  return undefined;
}
