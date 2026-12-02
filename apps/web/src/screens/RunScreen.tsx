import { type ReactNode, useState } from "react";
import {
  ACCEPT_REASONS,
  actionAllowed,
  DATASET_COLUMNS,
  datasetRows,
  describeEnd,
  describeRunError,
  EMPTY_CELL,
  formatCount,
  formatTimestamp,
  hasReported,
  isRunOver,
  reportGroups,
  routeHash,
  runDuration,
  type StartPermission,
  type SyncRun,
  type SyncRunReport,
  tallyRows,
  titleOf,
  useCancelRun,
  useRun,
  useScreenTitle,
  useStageAnnouncement,
  useStartPermission,
  warningName,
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
  Table,
  TBody,
  Td,
  THead,
  Th,
  Tr,
} from "../ui";
import { Async } from "./Async";
import { CellCode, StageBadge } from "./RunParts";

const reasonName = (code: string): string =>
  ACCEPT_REASONS.find((reason) => reason.code === code)?.name ?? code;

function CountList({
  counts,
  name,
}: {
  readonly counts: SyncRunReport["warnings"];
  readonly name: (code: string) => ReactNode;
}) {
  return (
    <ul className="flex flex-col gap-1 text-sm">
      {counts.map((item) => (
        <li key={item.code}>
          {name(item.code)} <span className="text-muted">({formatCount(item.count)}건)</span>
        </li>
      ))}
    </ul>
  );
}

/** What the run reported: counts and codes of each step, never a value of the source. */
function Report({ report }: { readonly report: SyncRunReport }) {
  if (!hasReported(report)) {
    return (
      <p className="text-sm text-muted">
        아직 보고가 없어요. 소스에서 받기 시작하면 이 보고가 채워져요.
      </p>
    );
  }
  const datasets = datasetRows(report);
  const tally = tallyRows(report);
  return (
    <div className="flex flex-col gap-5">
      <p className="text-xs text-muted">마지막 보고: {formatTimestamp(report.at)}</p>
      <div className="grid gap-6 md:grid-cols-2">
        {reportGroups(report).map((group) => (
          <div key={group.id}>
            <h3 className="mb-1 text-sm font-semibold">{group.title}</h3>
            <KeyValues items={group.rows.map((row) => [row.label, formatCount(row.value)])} />
          </div>
        ))}
      </div>
      <div>
        <h3 className="mb-1 text-sm font-semibold">데이터셋</h3>
        {datasets.length === 0 ? (
          <p className="text-sm text-muted">아직 받은 데이터셋이 없어요.</p>
        ) : (
          <Table aria-label="데이터셋별 보고">
            <THead>
              <tr>
                <Th>데이터셋</Th>
                <Th>읽은 범위</Th>
                {DATASET_COLUMNS.map(([key, label]) => (
                  <Th key={key} className="text-right">
                    {label}
                  </Th>
                ))}
              </tr>
            </THead>
            <TBody>
              {datasets.map((row) => (
                <Tr key={row.dataset}>
                  <Td>
                    <CellCode>{row.dataset}</CellCode>
                  </Td>
                  <Td className="whitespace-nowrap">{row.coverage}</Td>
                  {row.counts.map((count, index) => (
                    <Td key={DATASET_COLUMNS[index]?.[0]} className="text-right tabular-nums">
                      {formatCount(count)}
                    </Td>
                  ))}
                </Tr>
              ))}
            </TBody>
          </Table>
        )}
      </div>
      {tally.length > 0 ? (
        <div>
          <h3 className="mb-1 text-sm font-semibold">차이의 종류별 줄 수</h3>
          <Table aria-label="차이 집계">
            <THead>
              <tr>
                <Th>종류</Th>
                <Th>타입</Th>
                <Th>변화</Th>
                <Th className="text-right">줄 수</Th>
              </tr>
            </THead>
            <TBody>
              {tally.map((row) => (
                <Tr key={`${row.kind}/${row.type}/${row.change}`}>
                  <Td>{row.kindName}</Td>
                  <Td>
                    <CellCode>{row.type}</CellCode>
                  </Td>
                  <Td>{row.changeName}</Td>
                  <Td className="text-right tabular-nums">{formatCount(row.rows)}</Td>
                </Tr>
              ))}
            </TBody>
          </Table>
        </div>
      ) : null}
      <div>
        <h3 className="mb-1 text-sm font-semibold">문제와 경고</h3>
        {report.problems.length === 0 && report.warnings.length === 0 ? (
          <p className="text-sm text-muted">보고된 문제나 경고가 없어요.</p>
        ) : (
          <div className="flex flex-col gap-3">
            {report.problems.length > 0 ? (
              <CountList counts={report.problems} name={(code) => <Mono>{code}</Mono>} />
            ) : null}
            {report.warnings.length > 0 ? (
              <CountList counts={report.warnings} name={warningName} />
            ) : null}
          </div>
        )}
      </div>
    </div>
  );
}

/** The cancel button, the question before it is sent, and what the server answered. */
function CancelRun(props: {
  readonly id: number;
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
      title: "취소를 요청했어요",
      message:
        "아직 취소된 것은 아니에요. 서버가 안전한 지점에서 멈추면 단계가 ‘취소됨’으로 바뀌어요.",
      hint: "이 화면은 몇 초마다 자동으로 새로 읽어요.",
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
        description="취소를 요청하면 서버가 안전한 지점에서 실행을 멈춰요. 취소한 실행은 이어서 할 수 없어요. 필요하면 새 실행을 시작해야 해요."
        confirmLabel="취소 요청 보내기"
        cancelLabel="닫기"
      />
      <ResultNotice result={result} />
    </div>
  );
}

function RunFacts({ run }: { readonly run: SyncRun }) {
  const end = describeEnd(run);
  const items: (readonly [string, ReactNode])[] = [
    ["소스", <Mono key="source">{run.source_id}</Mono>],
    ["KG", run.kg],
    ["종류", <Mono key="kind">{run.kind}</Mono>],
    ["시작 방식", <Mono key="trigger">{run.trigger}</Mono>],
    ["적용 방식", <Mono key="mode">{run.apply_mode}</Mono>],
    ["받아들인 이유", run.accept.length === 0 ? "없음" : run.accept.map(reasonName).join(", ")],
    ["시작", formatTimestamp(run.started_at)],
    ["끝", run.ended_at === null ? "아직 진행 중이에요" : formatTimestamp(run.ended_at)],
    ["걸린 시간", runDuration(run) ?? EMPTY_CELL],
    ["마지막 갱신", formatTimestamp(run.updated_at)],
  ];
  if (run.cancel_asked_at !== null) {
    items.push(["취소 요청", `${formatTimestamp(run.cancel_asked_at)}에 요청했어요`]);
  }
  if (end) {
    items.push(
      [
        "결과",
        <Badge key="end" tone={end.tone}>
          {end.title}
        </Badge>,
      ],
      ["다음에 할 일", end.next],
    );
    if (run.end?.code) items.push(["끝 코드", <Mono key="code">{run.end.code}</Mono>]);
    if (run.end?.class) items.push(["끝 분류", <Mono key="class">{run.end.class}</Mono>]);
    if (run.end?.reason) items.push(["끝 이유", run.end.reason]);
  }
  return <KeyValues items={items} />;
}

function RunBody(props: {
  readonly run: SyncRun;
  readonly cancelAllowed: boolean;
  readonly permission: StartPermission;
  readonly newKey?: () => string;
}) {
  const { run, cancelAllowed, permission, newKey } = props;
  const over = isRunOver(run.stage);
  return (
    <>
      <Section
        title="진행 상황"
        aside={over ? undefined : "끝나기 전까지 몇 초마다 자동으로 새로 읽어요"}
      >
        <div className="mb-3">
          <StageBadge stage={run.stage} />
        </div>
        {run.stage === "awaiting_confirmation" ? (
          <div className="mb-3">
            <Notice>
              이 실행은 확인을 기다려요. 이 화면에서는 아직 확인하거나 버릴 수 없어요.
            </Notice>
          </div>
        ) : null}
        <RunFacts run={run} />
        {!over && permission === "denied" && !cancelAllowed ? (
          <div className="mt-3">
            <Notice tone="warn">
              실행을 취소하려면 operator 역할이 있어야 해요. operator 역할이 있는 토큰으로
              접속하세요.
            </Notice>
          </div>
        ) : null}
        {cancelAllowed ? (
          <div className="mt-4">
            <CancelRun id={run.id} asked={run.cancel_asked_at !== null} newKey={newKey} />
          </div>
        ) : null}
      </Section>
      <Section
        title="실행 보고서"
        note="이 실행이 한 일을 단계별로 센 것이에요. 소스의 값은 들어 있지 않아요."
      >
        <Report report={run.report} />
      </Section>
    </>
  );
}

export interface RunScreenProps {
  readonly id: number;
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
            permission={permission}
            newKey={newKey}
          />
        )}
      </Async>
    </>
  );
}
