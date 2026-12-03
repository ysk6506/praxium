/**
 * The reasons the safeguards found for a run, as the run screen shows them (ADR-0154, ADR-0161). The server gives the
 * reasons of a run in `guard`: a code, whether the reason stopped the run, and numbers that are `null` where the
 * reason has none. Pure functions: each reason in easy words, what it did to the run, whether the start can accept
 * it, and its numbers. The reasons hold codes and numbers only, never a value of the source.
 */
import type { SyncRunGuardReason } from "../api";
import { formatCount } from "./format";
import { ACCEPT_REASONS } from "./runs";

/** What a reason says in words: what it found, and what it did to the run when it did not stop it. */
interface ReasonWords {
  readonly found: string;
  /** What the run did instead of stopping. */
  readonly went: string;
}

const REASON_WORDS: Readonly<Record<string, ReasonWords>> = {
  first_apply: {
    found: "이 소스를 이 KG에 처음 적용하는 실행입니다.",
    went: "처음 적용이라서 소스의 모든 레코드로 KG를 계산했습니다.",
  },
  definitions_changed: {
    found: "마지막으로 적용한 뒤에 정의가 바뀌었습니다.",
    went: "정의가 바뀌어서 KG 전체를 다시 계산했습니다.",
  },
  computation_rules_changed: {
    found:
      "프로그램을 새 버전으로 올리면서 소스 사이에서 값을 고르는 계산 규칙이 바뀌었습니다. 정의는 바뀌지 않았습니다.",
    went: "계산 규칙이 바뀌어서 KG 전체를 다시 계산했습니다.",
  },
  incomplete: {
    found: "소스의 데이터셋 가운데 끝까지 읽지 못한 것이 있습니다.",
    went: "읽지 못한 데이터셋의 객체는 그대로 두고 나머지만 반영했습니다.",
  },
  mass_loss: {
    found: "한 객체 타입에서 한꺼번에 많은 객체가 사라집니다.",
    went: "사라지는 객체를 닫도록 넘겼습니다.",
  },
};

/** The name of a reason, as the start form calls it; a code the form does not know is shown as it came. */
export const guardReasonName = (code: string): string =>
  ACCEPT_REASONS.find((reason) => reason.code === code)?.name ?? code;

/** What a count of a thing is, in words: `3개`. */
const countOf = (count: number): string => `${formatCount(count)}개`;

/** The numbers of a reason, as label and value pairs; a number the server did not give (`null`) leaves no pair. */
export function guardFacts(
  reason: SyncRunGuardReason,
): (readonly [label: string, value: string])[] {
  const facts: (readonly [string, string])[] = [];
  if (reason.code === "mass_loss") {
    if (reason.type !== null) facts.push(["객체 타입", reason.type]);
    if (reason.closed !== null) facts.push(["닫으려는 객체", countOf(reason.closed)]);
    if (reason.live !== null) {
      facts.push(["살아 있는 객체", countOf(reason.live)]);
    } else {
      // The server does not count the live objects of a type that closes 500 or more (`live` is null then).
      const many = reason.closed !== null && reason.closed >= 500;
      facts.push([
        "살아 있는 객체",
        many ? "세지 않았습니다(닫으려는 객체가 500개 이상)" : "알 수 없습니다",
      ]);
    }
  }
  if (reason.code === "incomplete") {
    if (reason.datasets !== null) facts.push(["소스의 데이터셋", countOf(reason.datasets)]);
    if (reason.left_out !== null) {
      facts.push(["읽지 못했거나 받지 못한 데이터셋", countOf(reason.left_out)]);
    }
    if (reason.seen_only !== null) {
      facts.push(["보인 것만 읽은 데이터셋", countOf(reason.seen_only)]);
    }
  }
  return facts;
}

export interface GuardView {
  /** What tells one reason from another in a list: `mass_loss` comes once for each object type. */
  readonly key: string;
  readonly code: string;
  readonly name: string;
  readonly stop: boolean;
  /** Whether the screen knows the code: an unknown one is shown as it came, with no words of its own. */
  readonly known: boolean;
  /** What the safeguard found. */
  readonly found: string;
  /** What it did to the run: stopped it, or let it go on and what the run did. */
  readonly effect: string;
  /** Whether a start can accept it (`accept`) and what the person does, or that this run did. */
  readonly accept: string;
  /** Whether this run started with the reason accepted (`accept` of the run). */
  readonly accepted: boolean;
  readonly facts: readonly (readonly [label: string, value: string])[];
}

/** One reason in words. `accepted` says whether the run's own `accept` held the code. */
export function guardView(reason: SyncRunGuardReason, accepted: boolean): GuardView {
  const name = guardReasonName(reason.code);
  const words = Object.hasOwn(REASON_WORDS, reason.code) ? REASON_WORDS[reason.code] : undefined;
  const base = {
    key: `${reason.code}|${reason.type ?? ""}`,
    code: reason.code,
    name,
    stop: reason.stop,
    accepted,
    facts: guardFacts(reason),
  };
  if (words === undefined) {
    return {
      ...base,
      known: false,
      found: `이 화면이 모르는 이유입니다. 서버가 준 코드 ‘${reason.code}’를 그대로 보입니다.`,
      effect: reason.stop ? "이 이유로 실행이 멈췄습니다." : "멈추지 않고 넘어갔습니다.",
      accept: "이 이유를 받아들일 수 있는지는 서버의 안내서에서 확인하십시오.",
    };
  }
  if (reason.stop) {
    return {
      ...base,
      known: true,
      found: words.found,
      effect: "이 이유로 실행이 멈췄습니다. KG는 바뀌지 않았습니다.",
      accept: `받아들여도 된다고 확인했다면, 새 실행을 시작할 때 ‘받아들일 이유’에서 ‘${name}’을 고르십시오(accept: ${reason.code}).`,
    };
  }
  return {
    ...base,
    known: true,
    found: words.found,
    effect: `멈추지 않았습니다. ${words.went}`,
    accept: accepted
      ? "이 실행은 이 이유를 받아들이고 시작했습니다."
      : "멈추지 않는 이유로 넘어가서, 받아들이지 않아도 됐습니다.",
  };
}

/** The reasons of a run in words. A run an older server gave has no `guard`: it has no reason. */
export function guardViews(run: {
  readonly guard?: readonly SyncRunGuardReason[] | undefined;
  readonly accept?: readonly string[] | undefined;
}): GuardView[] {
  const accepted = run.accept ?? [];
  return (run.guard ?? []).map((reason) => guardView(reason, accepted.includes(reason.code)));
}

/** Whether a reason stopped the run. */
export const guardStopped = (views: readonly Pick<GuardView, "stop">[]): boolean =>
  views.some((view) => view.stop);

/** What the section says when the run has no reason: it is judged before the apply, so a run in work may not be yet. */
export function noGuardReason(options: {
  readonly over: boolean;
  /** The run ended as a safeguard's stop, yet the server gave no reason. */
  readonly stoppedWithout: boolean;
}): string {
  if (options.stoppedWithout) {
    return "이 실행은 안전장치가 멈췄는데 서버가 이유를 주지 않았습니다. 서버 로그를 확인하십시오.";
  }
  return options.over
    ? "안전장치가 찾은 이유가 없습니다."
    : "아직 찾은 이유가 없습니다. 안전장치는 KG에 적용하기 전에 판정합니다.";
}

/** The code the end of a run has when a safeguard stopped it (ADR-0130). */
export const GUARD_STOP_CODE = "ingest_guard_stop";
