import { type ReactNode, useState } from "react";
import {
  ACCEPT_REASONS,
  actionAllowed,
  applyModeName,
  applyModeReasonText,
  describeEnd,
  describeRunError,
  EMPTY_CELL,
  endClassName,
  formatTimestamp,
  isRunOver,
  kindName,
  routeHash,
  runDuration,
  runWarningName,
  type StartPermission,
  type SyncRun,
  titleOf,
  triggerName,
  useCancelRun,
  useRerunRun,
  useReviewRun,
  useRun,
  useScreenTitle,
  useStageAnnouncement,
  useStartPermission,
} from "../data";
import {
  Badge,
  Button,
  ConfirmDialog,
  KeyValues,
  Mono,
  Notice,
  PageHeader,
  ResultNotice,
  Section,
} from "../ui";
import { Async } from "./Async";
import { GuardSection } from "./RunGuard";
import { CellCode, StageBadge } from "./RunParts";
import { ProblemsSection } from "./RunProblems";
import { Report } from "./RunReport";

const reasonName = (code: string): string =>
  ACCEPT_REASONS.find((reason) => reason.code === code)?.name ?? code;

/**
 * A run that is over, run again with the same KG, source and way of applying (ADR-0254). The safeguards that were accepted are not
 * carried over: a run that stopped at one stops again until a person accepts it in a new start. The new run opens when it starts.
 */
function RerunRun(props: { readonly id: string; readonly newKey?: () => string }) {
  const { id, newKey } = props;
  const again = useRerunRun({
    newKey,
    onStarted: (run) => {
      globalThis.location.hash = routeHash({ page: "run", id: run.id });
    },
  });
  const failed = again.state.status === "error" ? again.state.error : undefined;
  const view = failed ? describeRunError(failed, "start") : undefined;
  return (
    <div className="flex flex-col gap-2">
      <div>
        <Button onClick={() => again.submit(id)} disabled={again.isPending}>
          같은 설정으로 다시 실행
        </Button>
      </div>
      <ResultNotice
        result={
          view
            ? { tone: "error", title: view.title, message: view.message, hint: view.hint }
            : undefined
        }
      />
    </div>
  );
}

/** The cancel button, the question before it is sent, and what the server answered. */
function CancelRun(props: {
  readonly id: string;
  readonly asked: boolean;
  readonly newKey?: () => string;
}) {
  const { id, asked, newKey } = props;
  const [asking, setAsking] = useState(false);
  const cancel = useCancelRun({ newKey });
  const failed = cancel.state.status === "error" ? cancel.state.error : undefined;
  const sent = asked || cancel.state.status === "success";

  async function confirm(): Promise<void> {
    await cancel.submit(id);
    setAsking(false);
  }

  let result: Parameters<typeof ResultNotice>[0]["result"];
  if (failed) {
    const view = describeRunError(failed, "cancel");
    result = { tone: "error", title: view.title, message: view.message, hint: view.hint };
  } else if (cancel.state.status === "success") {
    result = {
      tone: "success",
      title: "취소를 요청했습니다",
      message:
        "아직 취소된 것은 아닙니다. 서버가 안전한 지점에서 멈추면 단계가 ‘취소됨’으로 바뀝니다.",
      hint: "이 화면은 몇 초마다 자동으로 새로 읽습니다.",
    };
  }
  return (
    <div className="flex flex-col gap-2">
      {sent ? null : (
        <div>
          <Button variant="danger" onClick={() => setAsking(true)}>
            실행 취소
          </Button>
        </div>
      )}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        onConfirm={confirm}
        pending={cancel.isPending}
        danger
        title={`실행 ${id}을 취소할까요?`}
        description="취소를 요청하면 서버가 안전한 지점에서 실행을 멈춥니다. 취소한 실행은 이어서 할 수 없습니다. 필요하면 새 실행을 시작해야 합니다."
        confirmLabel="취소 요청 보내기"
        cancelLabel="닫기"
      />
      <ResultNotice result={result} />
    </div>
  );
}

type ResultView = Parameters<typeof ResultNotice>[0]["result"];

/** What to say after an answer to a review: the words of the error, or that the discard or the confirm was sent. */
function reviewResult(
  error:
    | { readonly title: string; readonly message: string; readonly hint?: ReactNode }
    | undefined,
  discarded: boolean,
  confirmed: boolean,
): ResultView {
  if (error) {
    return { tone: "error", title: error.title, message: error.message, hint: error.hint };
  }
  if (discarded) {
    return {
      tone: "success",
      title: "실행을 버렸습니다",
      message: "KG에는 아무것도 반영하지 않았습니다.",
    };
  }
  if (confirmed) {
    return {
      tone: "success",
      title: "적용을 요청했습니다",
      message: "서버가 KG에 반영하고 있습니다. 끝나면 단계가 ‘성공’으로 바뀝니다.",
      hint: "이 화면은 몇 초마다 자동으로 새로 읽습니다.",
    };
  }
  return undefined;
}

/**
 * The two answers to a run that waits for its review (REQ-449): apply the difference the report shows, or discard the
 * run. Each asks first. A confirm that finds the difference changed leaves the run waiting, and the notice says so.
 */
function ReviewRun(props: {
  readonly run: SyncRun;
  readonly confirmAllowed: boolean;
  readonly discardAllowed: boolean;
  readonly newKey?: () => string;
}) {
  const { run, confirmAllowed, discardAllowed, newKey } = props;
  const [asking, setAsking] = useState<"confirm" | "discard" | undefined>(undefined);
  const confirm = useReviewRun("confirm", { newKey });
  const discard = useReviewRun("discard", { newKey });
  const sent = asking === "discard" ? discard : confirm;
  const failed = [confirm, discard].find((m) => m.state.status === "error");
  const error = failed?.state.status === "error" ? failed.state.error : undefined;

  async function answer(): Promise<void> {
    if (asking === "discard") await discard.submit(run.id);
    else if (asking === "confirm") await confirm.submit(run.id);
    setAsking(undefined);
  }

  const result = reviewResult(
    error === undefined
      ? undefined
      : describeRunError(error, failed === discard ? "discard" : "confirm"),
    discard.state.status === "success",
    confirm.state.status === "success",
  );
  const done = discard.state.status === "success";
  return (
    <div className="flex flex-col gap-2">
      {run.review.changed ? (
        <Notice tone="warn">
          확인한 뒤에 차이가 달라져 적용하지 않았습니다. 아래 보고서의 새 차이를 확인하고 다시
          적용하거나 버리십시오.
        </Notice>
      ) : null}
      {done ? null : (
        <div className="flex flex-wrap gap-2">
          {confirmAllowed ? <Button onClick={() => setAsking("confirm")}>적용</Button> : null}
          {discardAllowed ? (
            <Button variant="danger" onClick={() => setAsking("discard")}>
              버리기
            </Button>
          ) : null}
        </div>
      )}
      <ConfirmDialog
        open={asking !== undefined}
        onOpenChange={(open) => setAsking(open ? asking : undefined)}
        onConfirm={answer}
        pending={sent.isPending}
        danger={asking === "discard"}
        title={asking === "discard" ? `실행 ${run.id}을 버릴까요?` : `실행 ${run.id}을 적용할까요?`}
        description={
          asking === "discard"
            ? "버리면 이 실행의 차이는 KG에 반영되지 않습니다. 필요하면 새 실행을 시작해야 합니다."
            : "아래 보고서의 차이를 KG에 반영합니다. 그 사이 차이가 달라지면 적용하지 않고 새 차이를 다시 보여 줍니다."
        }
        confirmLabel={asking === "discard" ? "버리기" : "적용"}
        cancelLabel="닫기"
      />
      <ResultNotice result={result} />
    </div>
  );
}

/** The words of the cause as the server gave them: one line, the secrets already taken out. They are the source's own words, so they are shown as text and never as markup. */
/** What a reader is told when there are words of a cause that the server did not give them (it decides who may read them). */
const CAUSE_NOT_SHOWN =
  "원인의 글에 소스의 낱말이 들어 있어서, 소스를 살펴볼 수 있는 역할(editor, operator, admin)만 볼 수 있습니다.";

function CauseText({ text }: { readonly text: string }) {
  return <span className="break-words">{text}</span>;
}

/** What a run that is over says of its end: the result, what to do next, and the code, class, reason and cause as the server gave them. */
function endItems(
  run: SyncRun,
  end: NonNullable<ReturnType<typeof describeEnd>>,
): (readonly [string, ReactNode])[] {
  const items: (readonly [string, ReactNode])[] = [
    [
      "결과",
      <Badge key="end" tone={end.tone}>
        {end.title}
      </Badge>,
    ],
    ["다음에 할 일", end.next],
  ];
  // The code is kept as it came: it is what a person gives the support to look the run up.
  if (run.end?.code) items.push(["끝 코드", <Mono key="code">{run.end.code}</Mono>]);
  if (run.end?.class) items.push(["끝 분류", endClassName(run.end.class)]);
  if (run.end?.reason) items.push(["끝 이유", run.end.reason]);
  const cause = run.end?.cause;
  if (cause?.shown && cause.text !== null)
    items.push(["끝 원인", <CauseText key="cause" text={cause.text} />]);
  else if (cause) items.push(["끝 원인", CAUSE_NOT_SHOWN]);
  return items;
}

function RunFacts({ run }: { readonly run: SyncRun }) {
  const end = describeEnd(run);
  const items: (readonly [string, ReactNode])[] = [
    ["소스", <Mono key="source">{run.source_id}</Mono>],
    ["KG", run.kg],
    ["종류", kindName(run.kind)],
    ["시작 방식", triggerName(run.trigger)],
    ["적용 방식", applyModeName(run.apply_mode)],
    ["받아들인 이유", run.accept.length === 0 ? "없음" : run.accept.map(reasonName).join(", ")],
    ["시작", formatTimestamp(run.started_at)],
    ["끝", run.ended_at === null ? "아직 진행 중입니다" : formatTimestamp(run.ended_at)],
    ["걸린 시간", runDuration(run) ?? EMPTY_CELL],
    ["마지막 갱신", formatTimestamp(run.updated_at)],
  ];
  // A run applied after review although it was not started to be says why, and what a person does (ADR-0252).
  if (run.apply_mode_reason) {
    items.splice(5, 0, ["확인을 거치는 이유", applyModeReasonText(run.apply_mode_reason)]);
  }
  if (run.cancel_asked_at !== null) {
    items.push(["취소 요청", `${formatTimestamp(run.cancel_asked_at)}에 요청했습니다`]);
  }
  if (end) items.push(...endItems(run, end));
  return <KeyValues items={items} />;
}

/** What went wrong after the run ended without changing how it ended, each with the server's words for why (or that there are words this reader may not read). */
function RunWarnings({ run }: { readonly run: SyncRun }) {
  const warnings = run.warnings ?? []; // a server older than this field does not send it
  if (warnings.length === 0) return null;
  return (
    <Section
      title="경고"
      note="실행 중이나 끝난 뒤에 아래 일이 잘못됐지만, 실행은 위 결과로 끝났습니다."
    >
      <ul className="flex flex-col gap-2 text-sm">
        {warnings.map((w) => (
          <li key={`${w.code}/${w.dataset ?? ""}`}>
            <p>
              {w.dataset ? <CellCode>{w.dataset}</CellCode> : null} {runWarningName(w)}
            </p>
            {w.cause ? (
              <p className="text-xs text-muted">
                {w.cause.shown && w.cause.text !== null ? (
                  <CauseText text={w.cause.text} />
                ) : (
                  CAUSE_NOT_SHOWN
                )}
              </p>
            ) : null}
          </li>
        ))}
      </ul>
    </Section>
  );
}

function RunBody(props: {
  readonly run: SyncRun;
  readonly cancelAllowed: boolean;
  readonly rerunAllowed: boolean;
  readonly confirmAllowed: boolean;
  readonly discardAllowed: boolean;
  readonly permission: StartPermission;
  readonly newKey?: () => string;
}) {
  const { run, cancelAllowed, rerunAllowed, confirmAllowed, discardAllowed, permission, newKey } =
    props;
  const over = isRunOver(run.stage);
  return (
    <>
      <Section
        title="진행 상황"
        aside={over ? undefined : "끝나기 전까지 몇 초마다 자동으로 새로 읽습니다"}
      >
        <div className="mb-3">
          <StageBadge stage={run.stage} />
        </div>
        {run.stage === "awaiting_confirmation" ? (
          <div className="mb-3">
            <Notice>
              이 실행은 확인을 기다립니다.{" "}
              {confirmAllowed || discardAllowed
                ? "아래 보고서의 차이를 확인한 뒤 적용하거나 버리십시오."
                : "적용하거나 버리려면 operator 역할이 있어야 합니다."}
            </Notice>
          </div>
        ) : null}
        <RunFacts run={run} />
        {!over && permission === "denied" && !cancelAllowed ? (
          <div className="mt-3">
            <Notice tone="warn">
              실행을 취소하려면 operator 역할이 있어야 합니다. operator 역할이 있는 토큰으로
              접속하십시오.
            </Notice>
          </div>
        ) : null}
        {run.stage === "awaiting_confirmation" ? (
          <div className="mt-4">
            <ReviewRun
              run={run}
              confirmAllowed={confirmAllowed}
              discardAllowed={discardAllowed}
              newKey={newKey}
            />
          </div>
        ) : null}
        {rerunAllowed ? (
          <div className="mt-4">
            <RerunRun id={run.id} newKey={newKey} />
          </div>
        ) : null}
        {cancelAllowed ? (
          <div className="mt-4">
            <CancelRun id={run.id} asked={run.cancel_asked_at !== null} newKey={newKey} />
          </div>
        ) : null}
      </Section>
      <RunWarnings run={run} />
      <GuardSection run={run} />
      <Section
        title="실행 보고서"
        note="이 실행이 한 일을 단계별로 센 것입니다. 소스의 값은 들어 있지 않습니다."
      >
        <Report report={run.report} />
      </Section>
      <ProblemsSection key={run.id} run={run} over={over} />
    </>
  );
}

export interface RunScreenProps {
  readonly id: string;
  /** Makes the `Idempotency-Key` of a cancel; tests give a counter. */
  readonly newKey?: () => string;
}

/** One run: where it is, how it ended and what to do next, what it reported, and a way to cancel it. */
export function RunScreen({ id, newKey }: RunScreenProps) {
  useScreenTitle(titleOf(`실행 ${id}`, "수집 실행"));
  const run = useRun(id);
  const permission = useStartPermission();
  const announcement = useStageAnnouncement(id, run.state.data?.run.stage);
  const list = routeHash({ page: "runs" });
  return (
    <>
      <PageHeader
        title={`실행 ${id}`}
        trail={[{ label: "수집 실행", href: list }, { label: `실행 ${id}` }]}
      />
      {/* In the page before anything is written into it, so a screen reader speaks when the stage changes. */}
      <output className="sr-only">{announcement}</output>
      <Async
        result={run}
        loadingLabel="실행을 불러오는 중"
        names={{}}
        back={{ label: "수집 실행으로", href: list }}
      >
        {(detail) => (
          <RunBody
            run={detail.run}
            cancelAllowed={actionAllowed(detail.actions, "cancel")}
            rerunAllowed={actionAllowed(detail.actions, "rerun")}
            confirmAllowed={actionAllowed(detail.actions, "confirm")}
            discardAllowed={actionAllowed(detail.actions, "discard")}
            permission={permission}
            newKey={newKey}
          />
        )}
      </Async>
    </>
  );
}
