import { memo, type ReactNode, useState } from "react";
import {
  describeProblemsError,
  EMPTY_CELL,
  type ErrorView,
  errorDetails,
  errorFacts,
  FOLD_LIMITS,
  foldText,
  hasFoldedText,
  type MoreState,
  PROBLEMS_NOTE,
  type ProblemPage,
  type ProblemsAsk,
  problemKindName,
  problemKindOptions,
  problemKindParams,
  problemLineKey,
  problemsAnnouncement,
  problemsEndNote,
  problemsRunNotes,
  problemsSummary,
  problemsUnreadableReason,
  type RecordProblem,
  type RecordProblems,
  readProblemKind,
  routeHash,
  type SyncRun,
  useHashParams,
  useNewerRun,
  useRecordProblems,
  visibleText,
} from "../data";
import {
  Button,
  ButtonLink,
  Coded,
  EmptyState,
  ErrorState,
  LoadingState,
  Mono,
  Notice,
  ResultNotice,
  Section,
  SelectField,
  Table,
  TBody,
  Td,
  THead,
  Th,
  Tr,
} from "../ui";
import { RunLink } from "./RunParts";

/** A text of the source, folded to its first characters until the line is opened. It is drawn as text, never as markup. */
function Text(props: {
  readonly text: string;
  readonly limit: number;
  readonly open: boolean;
  readonly mono?: boolean;
}) {
  const safe = visibleText(props.text);
  const shown = props.open ? safe : foldText(safe, props.limit).text;
  if (shown === "") return <span className="text-muted">{EMPTY_CELL}</span>;
  return props.mono ? <Mono>{shown}</Mono> : <span className="wrap-anywhere">{shown}</span>;
}

/** One line. It is kept as it is while the screen is drawn again (the run is read every few seconds), so a long list stays cheap. */
const ProblemRow = memo(function ProblemRow({
  line,
  number,
}: {
  readonly line: RecordProblem;
  readonly number: number;
}) {
  const [open, setOpen] = useState(false);
  const foldable = hasFoldedText(line);
  return (
    <Tr>
      <Td>
        <Coded code={line.kind}>{problemKindName(line.kind)}</Coded>
      </Td>
      <Td>
        <Text text={line.dataset} limit={FOLD_LIMITS.dataset} open={open} mono />
      </Td>
      <Td>
        <Text text={line.key} limit={FOLD_LIMITS.key} open={open} mono />
      </Td>
      <Td>
        {line.field === "" ? (
          <span className="text-muted">레코드 전체</span>
        ) : (
          <Text text={line.field} limit={FOLD_LIMITS.field} open={open} mono />
        )}
      </Td>
      <Td className="min-w-64">
        <Text text={line.reason} limit={FOLD_LIMITS.reason} open={open} />
      </Td>
      <Td>
        {foldable ? (
          <Button
            variant="ghost"
            aria-expanded={open}
            aria-label={`${number}번째 줄 ${open ? "접기" : "펼치기"}`}
            onClick={() => setOpen(!open)}
          >
            {open ? "접기" : "펼치기"}
          </Button>
        ) : null}
      </Td>
    </Tr>
  );
});

const ProblemsTable = memo(function ProblemsTable({
  rows,
}: {
  readonly rows: readonly RecordProblem[];
}) {
  return (
    <Table aria-label="레코드 문제 목록">
      <THead>
        <tr>
          <Th>종류</Th>
          <Th>데이터셋</Th>
          <Th>키</Th>
          <Th>필드</Th>
          <Th>이유</Th>
          <Th>
            <span className="sr-only">긴 글 펼치기와 접기</span>
          </Th>
        </tr>
      </THead>
      <TBody>
        {rows.map((line, position) => (
          <ProblemRow key={problemLineKey(line)} line={line} number={position + 1} />
        ))}
      </TBody>
    </Table>
  );
});

/** An error of the list. What a person can do nothing about is told as a statement; what a retry may mend is an alert. */
function Failure(props: {
  readonly error: ErrorView;
  readonly ask: ProblemsAsk;
  readonly onRetry: () => void;
  readonly onClear: () => void;
}) {
  const { view, action } = describeProblemsError(props.error, props.ask);
  if (action === "none") {
    return (
      <EmptyState title={view.title}>
        {view.message} {view.hint}
      </EmptyState>
    );
  }
  let button: ReactNode;
  if (action === "settings") {
    button = (
      <ButtonLink variant="primary" href={routeHash({ page: "settings" })}>
        접속 설정으로 이동
      </ButtonLink>
    );
  } else if (action === "clear-filter") {
    button = <Button onClick={props.onClear}>필터링 지우기</Button>;
  } else button = <Button onClick={props.onRetry}>다시 시도</Button>;
  return (
    <ErrorState
      title={view.title}
      message={view.message}
      hint={view.hint}
      facts={errorFacts(view)}
      details={errorDetails(view)}
      action={button}
    />
  );
}

/** What the next page's read says when it failed: in the list, so the lines already read stay. */
function MoreFailure(props: {
  readonly more: Extract<MoreState, { status: "error" }>;
  readonly ask: ProblemsAsk;
}) {
  const { view } = describeProblemsError(props.more.error, props.ask);
  return (
    <ResultNotice
      result={{
        tone: "error",
        title: "더 읽지 못했습니다",
        message: view.message,
        hint: view.hint,
      }}
    />
  );
}

/** The empty list: the source has no problem at all, or none of the kind chosen. */
function NoProblems(props: { readonly kind: string | undefined; readonly onClear: () => void }) {
  const { kind, onClear } = props;
  if (kind === undefined) {
    return (
      <EmptyState title="문제가 없습니다">지금 KG에 이 소스의 레코드 문제가 없습니다.</EmptyState>
    );
  }
  return (
    <EmptyState
      title="이 종류의 문제가 없습니다"
      action={<Button onClick={onClear}>필터링 지우기</Button>}
    >
      {`지금 KG에 ‘${problemKindName(kind)}’ 문제가 없습니다. 다른 종류를 고르거나 필터링을 지우십시오.`}
    </EmptyState>
  );
}

/** "More": reads the next page; it waits while one is being read. */
function MoreButton(props: { readonly more: MoreState; readonly onMore: () => void }) {
  const loading = props.more.status === "loading";
  return (
    <div>
      <Button onClick={props.onMore} disabled={loading}>
        {loading ? "불러오는 중" : "더 보기"}
      </Button>
    </div>
  );
}

/** The list once its first page is read: the lines, what is not shown and how to read on. */
function ProblemsReady(props: {
  readonly kind: string | undefined;
  readonly ask: ProblemsAsk;
  readonly onClear: () => void;
  readonly list: RecordProblems;
  readonly first: ProblemPage;
  readonly last: ProblemPage;
}) {
  const { kind, ask, onClear, list, first, last } = props;
  const { rows, more } = list;
  const next = last.next;
  if (rows.length === 0 && next === null) return <NoProblems kind={kind} onClear={onClear} />;
  const end =
    next === null
      ? problemsEndNote({
          total: first.total,
          shown: rows.length,
          truncated: last.truncated,
          reason: last.reason,
        })
      : undefined;
  return (
    <div className="flex flex-col gap-3">
      <output className="sr-only">
        {list.added === undefined ? "" : problemsAnnouncement(list.added, rows.length)}
      </output>
      <p className="text-sm text-muted">
        {problemsSummary({ total: first.total, shown: rows.length, kind })}
      </p>
      {rows.length > 0 ? <ProblemsTable rows={rows} /> : null}
      {end ? <Notice tone="warn">{end}</Notice> : null}
      {more.status === "error" ? <MoreFailure more={more} ask={ask} /> : null}
      {next === null ? null : <MoreButton more={more} onMore={list.loadMore} />}
    </div>
  );
}

function ProblemLines(props: {
  readonly kind: string | undefined;
  readonly ask: ProblemsAsk;
  readonly onClear: () => void;
  readonly run: SyncRun;
  readonly over: boolean;
}) {
  const { kind, ask, onClear, run, over } = props;
  const list = useRecordProblems({ kg: run.kg, sourceId: run.source_id }, kind, over);
  const { state } = list.first;
  const first = state.data;
  if (state.status === "error") {
    return <Failure error={state.error} ask={ask} onRetry={list.first.reload} onClear={onClear} />;
  }
  if (first === undefined || list.last === undefined) {
    return <LoadingState label="문제 목록을 불러오는 중" />;
  }
  return (
    <ProblemsReady
      kind={kind}
      ask={ask}
      onClear={onClear}
      list={list}
      first={first}
      last={list.last}
    />
  );
}

/**
 * The problems the KG holds now for the source of this run. The kind filter is in the address; a new filter is a new
 * list that starts from the first page. The list is read when the screen opens and once more when the run is over,
 * never every few seconds.
 */
export function ProblemsSection({ run, over }: { readonly run: SyncRun; readonly over: boolean }) {
  const { params, set } = useHashParams();
  const kind = readProblemKind(params);
  const newer = useNewerRun(run, over);
  const unreadable = problemsUnreadableReason(run);
  const options = problemKindOptions(run.report.problems, kind);
  const clear = (): void => set(problemKindParams(undefined), "push");
  const ask: ProblemsAsk = { kg: run.kg, sourceId: run.source_id, kind };
  return (
    <Section title="레코드 문제" note={PROBLEMS_NOTE}>
      <div className="mb-3 flex flex-col gap-2">
        {problemsRunNotes({ over, newerRun: newer }).map((note) => (
          <Notice key={note}>{note}</Notice>
        ))}
        {newer === undefined ? null : (
          <p className="text-sm">
            <RunLink id={newer} /> 보기
          </p>
        )}
      </div>
      {unreadable !== undefined ? (
        <EmptyState title="문제 목록을 읽을 수 없습니다">{unreadable}</EmptyState>
      ) : (
        <>
          {options.length > 0 ? (
            <div className="mb-3 flex flex-wrap items-end gap-3">
              <SelectField
                label="종류로 필터링"
                description="건수는 이 실행이 보고한 수입니다."
                value={kind ?? ""}
                onChange={(value) =>
                  set(problemKindParams(value === "" ? undefined : value), "push")
                }
                options={[
                  { value: "", label: "모든 종류" },
                  ...options.map((option) => ({ value: option.code, label: option.label })),
                ]}
              />
              {kind === undefined ? null : <Button onClick={clear}>필터링 지우기</Button>}
            </div>
          ) : null}
          {/* A new filter is a new list: it starts at the first page and keeps nothing of the old one. */}
          <ProblemLines
            key={kind ?? ""}
            kind={kind}
            ask={ask}
            onClear={clear}
            run={run}
            over={over}
          />
        </>
      )}
    </Section>
  );
}
