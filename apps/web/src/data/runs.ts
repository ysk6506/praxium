/**
 * The runs of the sources, as the screen needs them (ADR-0135, ADR-0140). Pure functions: the words for a stage and
 * for the end of a run, the safeguard reasons a start may accept, the body of a start, what the address keeps of the
 * list of runs, and the way an error of these routes is told. The reads and writes are in `runsHooks.ts`.
 *
 * The words are written in plain Korean and say what to do next. The screen's look is not decided here.
 */
import type { QueryObject, SyncRun, SyncRunStage, SyncRunStart } from "../api";
import type { ErrorView } from "./errors";

/** The tones a stage is shown in; the screen maps them to its badges. A tone never stands alone: the stage has a name. */
export type StageTone = "accent" | "ok" | "danger" | "warn" | "neutral";

/** The stages in which a run is still at work, in the order the work is done. */
export const WORKING_STAGES = [
  "receiving",
  "computing",
  "awaiting_confirmation",
  "applying",
  "volatile",
  "settling",
] as const satisfies readonly SyncRunStage[];

/** The stages in which a run is over: it will not change again. */
export const ENDED_STAGES = [
  "succeeded",
  "failed",
  "canceled",
  "discarded",
] as const satisfies readonly SyncRunStage[];

const STAGE_NAMES: Readonly<Record<SyncRunStage, string>> = {
  receiving: "소스에서 받는 중",
  computing: "계산하는 중",
  awaiting_confirmation: "확인을 기다리는 중",
  applying: "KG에 적용하는 중",
  volatile: "변동 값을 반영하는 중",
  settling: "마무리하는 중",
  succeeded: "성공",
  failed: "실패",
  canceled: "취소됨",
  discarded: "버려짐",
};

/** What a stage is called on the screen; a stage the table does not know is shown as it came. */
export function stageName(stage: string): string {
  return Object.hasOwn(STAGE_NAMES, stage) ? STAGE_NAMES[stage as SyncRunStage] : stage;
}

/** Whether the run is over. A stage this table does not know is not over: the server decides, and the screen reads on. */
export const isRunOver = (stage: string): boolean =>
  (ENDED_STAGES as readonly string[]).includes(stage);

export function stageTone(stage: string): StageTone {
  switch (stage) {
    case "succeeded":
      return "ok";
    case "failed":
      return "danger";
    case "canceled":
      return "warn";
    case "discarded":
      return "neutral";
    default:
      return "accent";
  }
}

const KIND_NAMES: Readonly<Record<string, string>> = {
  full: "전체 읽기",
  incremental: "증분 읽기",
  stream: "스트림 읽기",
};

const TRIGGER_NAMES: Readonly<Record<string, string>> = {
  manual: "직접 시작",
};

const APPLY_MODE_NAMES: Readonly<Record<string, string>> = {
  auto: "자동 적용",
  after_review: "확인 뒤 적용",
};

const END_CLASS_NAMES: Readonly<Record<string, string>> = {
  config: "설정 문제",
  transient: "일시적 문제",
  product: "프락시움 안의 문제",
};

/** A name from a table; a value the table does not know is shown as it came, so a new value of the server is not hidden. */
const nameOf = (names: Readonly<Record<string, string>>, value: string): string =>
  Object.hasOwn(names, value) ? (names[value] ?? value) : value;

/** What a run does (`kind`): `full` is the whole read of a source. */
export const kindName = (kind: string): string => nameOf(KIND_NAMES, kind);

/** What started a run (`trigger`): `manual` is a person's call of the API or of the command line. */
export const triggerName = (trigger: string): string => nameOf(TRIGGER_NAMES, trigger);

/** How a run goes on to the apply (`apply_mode`). */
export const applyModeName = (mode: string): string => nameOf(APPLY_MODE_NAMES, mode);

const APPLY_MODE_REASON_TEXTS: Readonly<Record<string, string>> = {
  first_run_high_risk:
    "위험 등급이 높은 정의가 닿는 소스의 첫 실행이라서 사람의 확인을 기다립니다.",
  schedule_after_review: "일정이 '확인 뒤 적용'으로 시작한 실행이라서 사람의 확인을 기다립니다.",
};

/**
 * Why a run that was started to apply by itself waits for a person (`apply_mode_reason`): a sentence in the words of the screen for a code it knows, and the message of the
 * server, as it came, for one it does not, so that a new reason is not hidden.
 */
export const applyModeReasonText = (reason: { code: string; message: string }): string =>
  Object.hasOwn(APPLY_MODE_REASON_TEXTS, reason.code)
    ? (APPLY_MODE_REASON_TEXTS[reason.code] ?? reason.message)
    : reason.message;

/** Why a run failed (`end.class`): a setting a person mends, trouble that passes, or a fault of the product. */
export const endClassName = (endClass: string): string => nameOf(END_CLASS_NAMES, endClass);

/** How often a run that is not over is read again, in milliseconds. */
export const RUN_POLL_MS = 3000;

/** What a screen reader is told when the stage of a run changes. */
export const stageChangeMessage = (id: number, from: string, to: string): string =>
  `실행 ${id}의 단계가 바뀌었습니다. 이전: ${stageName(from)}, 지금: ${stageName(to)}.`;

/** The safeguard reasons a start may accept (`accept`), in the order the form lists them. */
export type AcceptCode = NonNullable<SyncRunStart["accept"]>[number];

export interface AcceptReason {
  readonly code: AcceptCode;
  readonly name: string;
  /** What the reason means and what to look at before accepting it. */
  readonly help: string;
}

export const ACCEPT_REASONS: readonly AcceptReason[] = [
  {
    code: "first_apply",
    name: "처음 적용",
    help: "이 소스를 처음 적용합니다. 새 소스의 첫 실행은 이 이유를 받아들여야 KG에 적용됩니다. 받아들이지 않으면 안전장치가 멈춰서 실행이 취소로 끝납니다.",
  },
  {
    code: "definitions_changed",
    name: "정의가 바뀜",
    help: "마지막으로 적용한 뒤에 정의가 바뀌었습니다. 바뀐 정의로 KG를 다시 계산해 적용해도 되는지 확인한 뒤에 받아들이십시오.",
  },
  {
    code: "computation_rules_changed",
    name: "계산 규칙이 바뀜",
    help: "프로그램의 버전이 바뀌면서 소스 사이에서 값을 고르는 계산 규칙이 바뀌어 KG 전체를 다시 계산합니다. 정의는 바뀌지 않았습니다. 새 규칙으로 계산한 결과를 적용해도 되는지 확인한 뒤에 받아들이십시오.",
  },
  {
    code: "incomplete",
    name: "읽기가 불완전함",
    help: "소스의 데이터셋 가운데 끝까지 읽지 못했거나 보인 것만 읽은 것이 있습니다. 소스가 정상인지 확인한 뒤에 받아들이십시오.",
  },
  {
    code: "mass_loss",
    name: "객체가 많이 사라짐",
    help: "한 객체 타입에서 한꺼번에 많은 객체가 사라집니다. 소스의 데이터가 정말 줄었는지 확인한 뒤에 받아들이십시오.",
  },
];

/** The `first_apply` reason, which a source's first run needs. */
export const FIRST_APPLY: AcceptCode = "first_apply";

/** The reasons chosen, in the order of the form whatever order they were chosen in; what is no reason is left out. */
export function acceptedReasons(chosen: Iterable<string>): AcceptCode[] {
  const wanted = new Set(chosen);
  return ACCEPT_REASONS.filter((reason) => wanted.has(reason.code)).map((reason) => reason.code);
}

/** Choose or let go of one reason in a list of chosen ones. */
export function toggleReason(chosen: readonly string[], code: string, on: boolean): AcceptCode[] {
  return acceptedReasons(on ? [...chosen, code] : chosen.filter((c) => c !== code));
}

/** The KG a start is for when the person does not change it. */
export const DEFAULT_KG = "main";

export interface StartForm {
  readonly kg: string;
  readonly sourceId: string;
  readonly accept: readonly string[];
  /** Apply only after a person confirms the difference (`apply: "after_review"`). */
  readonly review?: boolean;
}

/** The words for what is wrong with the form, by field; empty when nothing is. */
export interface StartProblems {
  readonly kg?: string;
  readonly source?: string;
}

/** The adapter of a source that reads files. A server does not read files; the command line does (REQ-710). */
export const FILE_ADAPTER = "file";

/** The part of a source that decides whether this screen can start it. */
export interface StartableSource {
  readonly id: string;
  readonly disabled: boolean;
  readonly adapter: string;
}

/** Whether a source is read from files, which only `praxium ingest run` on the command line does. */
export const isFileSource = (source: Pick<StartableSource, "adapter">): boolean =>
  source.adapter === FILE_ADAPTER;

/** Why a source is not started from this screen: it is turned off, or it reads files. Nothing when it can be. */
export function startBlock(source: Omit<StartableSource, "id">): string | undefined {
  if (source.disabled) return "꺼진 소스입니다. 정의에서 소스를 켠 뒤에 시작하십시오.";
  if (isFileSource(source)) {
    return "파일 소스는 서버에서 실행하지 않습니다. 명령줄의 praxium ingest run으로 수집하십시오.";
  }
  return undefined;
}

/** What is wrong with the form before it is sent. A source that is turned off or reads files is not started from here. */
export function startProblems(
  form: Pick<StartForm, "kg" | "sourceId">,
  sources: readonly StartableSource[],
): StartProblems {
  const problems: { kg?: string; source?: string } = {};
  if (form.kg.trim() === "") problems.kg = "KG의 이름이나 별칭을 입력하십시오.";
  const source = sources.find((s) => s.id === form.sourceId);
  const block = source === undefined ? "실행할 소스를 고르십시오." : startBlock(source);
  if (block !== undefined) problems.source = block;
  return problems;
}

/** The body of a start. The reasons are in a fixed order and left out when none is chosen, so one attempt is one body. */
export function startBody(form: StartForm): SyncRunStart {
  const accept = acceptedReasons(form.accept);
  const base = { kg: form.kg.trim(), source_id: form.sourceId };
  const body = form.review === true ? { ...base, apply: "after_review" as const } : base;
  return accept.length === 0 ? body : { ...body, accept };
}

/** The label of a source in the list the person picks from; it says why a source cannot be picked. */
export function sourceLabel(source: StartableSource & { readonly name: string }): string {
  let why = "";
  if (source.disabled) why = " · 꺼짐";
  else if (isFileSource(source)) why = " · 파일 소스";
  return `${source.name} (${source.id})${why}`;
}

/** Whether a source has not run yet in any KG: its first run stops at the safeguard unless it accepts `first_apply`. */
export const neverRan = (source: { readonly last_run: unknown }): boolean =>
  source.last_run === null;

/** How the end of a run reads: what happened, and what to do next. */
export interface EndView {
  readonly tone: StageTone;
  readonly title: string;
  readonly next: string;
}

const FAILURES: Readonly<Record<string, EndView>> = {
  config: {
    tone: "danger",
    title: "정의나 설정 때문에 실패했습니다",
    next: "정의, 시크릿, 소스 설정을 고친 뒤에 다시 시작하십시오. 서버 로그에 자세한 이유가 있습니다.",
  },
  transient: {
    tone: "danger",
    title: "일시적인 문제로 실패했습니다",
    next: "잠시 뒤에 같은 설정으로 다시 시작해 보십시오. 되풀이되면 소스나 서버의 상태를 확인하십시오.",
  },
  product: {
    tone: "danger",
    title: "프락시움 안의 문제로 실패했습니다",
    next: "다시 시작해도 같으면 서버 로그를 확인하고 서버 운영자에게 알리십시오.",
  },
};

const FAILED_UNKNOWN: EndView = {
  tone: "danger",
  title: "실패했습니다",
  next: "다시 시작해 보고, 같으면 서버 로그를 확인하십시오.",
};

/** What the end of a run means and what to do next; nothing while the run is not over. */
export function describeEnd(run: Pick<SyncRun, "stage" | "end">): EndView | undefined {
  if (!isRunOver(run.stage)) return undefined;
  switch (run.stage) {
    case "succeeded":
      return {
        tone: "ok",
        title: "성공했습니다",
        next: "KG에 반영되었습니다. KG 목록에서 객체를 확인할 수 있습니다.",
      };
    case "canceled":
      return run.end?.code === "ingest_guard_stop"
        ? {
            tone: "warn",
            title: "안전장치가 멈췄습니다",
            next: "멈춘 이유는 아래 '안전장치' 구역에 있습니다. 이유를 확인한 뒤, 받아들일 이유만 골라 다시 시작하십시오. 새 소스의 첫 실행이면 '처음 적용'이 필요합니다. 프로그램을 새 버전으로 올린 뒤의 첫 실행이면 정의를 바꾸지 않았어도 '계산 규칙이 바뀜'으로 멈출 수 있습니다.",
          }
        : {
            tone: "warn",
            title: "취소되었습니다",
            next: "필요하면 새 실행을 시작하십시오. 취소한 실행은 이어서 할 수 없습니다.",
          };
    case "discarded":
      return {
        tone: "neutral",
        title: "버려졌습니다",
        next: "이 실행은 더 진행하지 않습니다. 필요하면 새 실행을 시작하십시오.",
      };
    default:
      return Object.hasOwn(FAILURES, run.end?.class ?? "")
        ? FAILURES[run.end?.class ?? ""]
        : FAILED_UNKNOWN;
  }
}

/** A span of time in words: `3분 5초`. Under a second says so. */
export function formatDuration(ms: number): string {
  const seconds = Math.floor(Math.max(0, ms) / 1000);
  if (seconds < 1) return "1초 미만";
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (hours > 0) return `${hours}시간 ${minutes}분`;
  return minutes > 0 ? `${minutes}분 ${seconds % 60}초` : `${seconds}초`;
}

/** How long a run that is over took; nothing while it goes on (the screen has no clock of its own to measure with). */
export function runDuration(run: Pick<SyncRun, "started_at" | "ended_at">): string | undefined {
  if (run.ended_at === null) return undefined;
  const span = Date.parse(run.ended_at) - Date.parse(run.started_at);
  return Number.isNaN(span) ? undefined : formatDuration(span);
}

/** Whether an action is allowed, by the `allowed_actions` of an answer; an action the answer does not list is not. */
export const actionAllowed = (
  actions: readonly { readonly action: string; readonly allowed: boolean }[],
  action: string,
): boolean => actions.some((a) => a.action === action && a.allowed);

/** Whether the roles of the caller let it start and cancel runs: only the operator role does (ADR-0135). */
export const canStartRuns = (roles: readonly string[]): boolean => roles.includes("operator");

/** The filter of the stage of the list of runs: all of them, the ones not over, or one of the ends. */
export const STAGE_FILTERS = ["all", "open", ...ENDED_STAGES] as const;
export type StageFilter = (typeof STAGE_FILTERS)[number];

const STAGE_FILTER_NAMES: Readonly<Record<StageFilter, string>> = {
  all: "모든 단계",
  open: "진행 중",
  succeeded: STAGE_NAMES.succeeded,
  failed: STAGE_NAMES.failed,
  canceled: STAGE_NAMES.canceled,
  discarded: STAGE_NAMES.discarded,
};

export const stageFilterName = (filter: StageFilter): string => STAGE_FILTER_NAMES[filter];

/** What the address keeps of the list of runs: which source, which KG and which stage it shows. */
export interface RunsView {
  readonly source: string | undefined;
  readonly kg: string | undefined;
  readonly stage: StageFilter;
}

export function readRunsView(params: URLSearchParams): RunsView {
  const stage = STAGE_FILTERS.find((s) => s === params.get("stage"));
  return {
    source: params.get("source") || undefined,
    kg: params.get("kg") || undefined,
    stage: stage ?? "all",
  };
}

/** The pairs of the address for a view; what is the default writes no pair. */
export function runsViewParams(view: RunsView): Record<string, string | undefined> {
  return {
    source: view.source,
    kg: view.kg,
    stage: view.stage === "all" ? undefined : view.stage,
  };
}

/** The query of one page of the list of runs for a view. */
export function runsQuery(
  view: RunsView,
  page: { readonly limit: number; readonly cursor?: string | undefined },
): QueryObject {
  const filter: Record<string, QueryObject> = {};
  if (view.kg !== undefined) filter.kg = { equals: view.kg };
  if (view.source !== undefined) filter.source_id = { equals: view.source };
  if (view.stage === "open") filter.stage = { in: [...WORKING_STAGES] };
  else if (view.stage !== "all") filter.stage = { equals: view.stage };
  return {
    limit: page.limit,
    cursor: page.cursor,
    ...(Object.keys(filter).length === 0 ? {} : { filter }),
  };
}

/** Whether a view narrows the list at all. */
export const isFiltered = (view: RunsView): boolean =>
  view.source !== undefined || view.kg !== undefined || view.stage !== "all";

/** Whether a page of runs has one that is not over, so the page is read again. */
export const hasOpenRun = (runs: readonly Pick<SyncRun, "stage">[]): boolean =>
  runs.some((run) => !isRunOver(run.stage));

/** What an error of these routes came from: a start, a cancel, or a read. */
export type RunAction = "start" | "cancel" | "confirm" | "discard" | "read";

const ROLE_VERB: Readonly<Record<Exclude<RunAction, "read">, string>> = {
  start: "시작하",
  cancel: "취소하",
  confirm: "적용하",
  discard: "버리",
};

/** The number of the run an error says is open (`conflict.ingest_run_open`), when it says one. */
export function openRunOf(error: Pick<ErrorView, "code" | "params">): number | undefined {
  if (error.code !== "conflict.ingest_run_open") return undefined;
  const no = error.params?.run_id;
  return typeof no === "number" && Number.isInteger(no) && no >= 1 ? no : undefined;
}

/**
 * An error of a start or a cancel in the words of what was tried. A refusal for the role names the role the action
 * needs; the other errors are told by their code (`errors.ts`).
 */
export function describeRunError(error: ErrorView, action: RunAction): ErrorView {
  if (error.kind !== "permission" || action === "read") return error;
  return {
    ...error,
    title: "권한이 없습니다",
    message: `수집 실행을 ${ROLE_VERB[action]}려면 operator 역할이 있어야 합니다.`,
    hint: "operator 역할이 있는 토큰으로 접속하십시오. 역할은 서버 관리자가 정합니다.",
  };
}
