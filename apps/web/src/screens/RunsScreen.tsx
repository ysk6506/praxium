import { type ReactNode, useState } from "react";
import {
  ACCEPT_REASONS,
  attachIssues,
  DEFAULT_KG,
  describeRunError,
  EMPTY_CELL,
  type ErrorView,
  FIRST_APPLY,
  fieldErrorMessage,
  formatTimestamp,
  type IngestSource,
  isFiltered,
  neverRan,
  openRunOf,
  PAGE_SIZES,
  type RunsView,
  readRunsView,
  routeHash,
  runDuration,
  runsViewParams,
  STAGE_FILTERS,
  type StartPermission,
  type StartProblems,
  sourceLabel,
  stageFilterName,
  startBody,
  startProblems,
  titleOf,
  toggleReason,
  useHashParams,
  useKgs,
  usePager,
  useRunList,
  useScreenTitle,
  useSources,
  useStartPermission,
  useStartRun,
} from "../data";
import {
  Badge,
  Button,
  Checkbox,
  EmptyState,
  Form,
  LoadingState,
  Notice,
  PageHeader,
  Pagination,
  ResultNotice,
  Section,
  SelectField,
  SubmitButton,
  Table,
  TBody,
  Td,
  TextField,
  THead,
  Th,
  Tr,
} from "../ui";
import { Async } from "./Async";
import { CellCode, RunLink, StageBadge } from "./RunParts";

function SourceRow({ source }: { readonly source: IngestSource }) {
  const last = source.last_run;
  return (
    <Tr>
      <Td>
        <CellCode>{source.id}</CellCode>
      </Td>
      <Td>{source.name}</Td>
      <Td>
        <CellCode>{source.adapter}</CellCode>
      </Td>
      <Td className="text-right tabular-nums">{source.datasets.length}</Td>
      <Td>{source.disabled ? <Badge tone="warn">꺼짐</Badge> : <Badge tone="ok">켜짐</Badge>}</Td>
      <Td>
        {last ? (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <RunLink id={last.id} />
            <StageBadge stage={last.stage} />
            <span className="text-xs whitespace-nowrap text-muted">
              {last.kg} · {formatTimestamp(last.started_at)}
            </span>
          </span>
        ) : (
          "실행한 적 없음"
        )}
      </Td>
    </Tr>
  );
}

/** The sources the definitions have, with the run each had last. */
function SourcesSection({ sources }: { readonly sources: readonly IngestSource[] }) {
  return (
    <Section
      title="소스"
      note="정의에 있는 소스예요. 열려 있는 실행이 있으면 이 표를 몇 초마다 자동으로 새로 읽어요."
    >
      {sources.length === 0 ? (
        <EmptyState title="소스가 없어요">
          정의에 소스와 매핑이 있어야 수집을 시작할 수 있어요. 정의를 올린 뒤에 이 화면을 다시 열어
          주세요.
        </EmptyState>
      ) : (
        <Table aria-label="소스 목록">
          <THead>
            <tr>
              <Th>ID</Th>
              <Th>이름</Th>
              <Th>어댑터</Th>
              <Th className="text-right">데이터셋</Th>
              <Th>상태</Th>
              <Th>마지막 실행</Th>
            </tr>
          </THead>
          <TBody>
            {sources.map((source) => (
              <SourceRow key={source.id} source={source} />
            ))}
          </TBody>
        </Table>
      )}
    </Section>
  );
}

const isText = (value: string | undefined): value is string => value !== undefined && value !== "";

/** What to show of a failed start: the words of the error, and a link to the run that is open when the error names one. */
function startFailure(error: ErrorView) {
  const view = describeRunError(error, "start");
  const open = openRunOf(view);
  return {
    tone: "error" as const,
    title: view.title,
    message: view.message,
    hint:
      open === undefined ? (
        view.hint
      ) : (
        <>
          {view.hint} <a href={routeHash({ page: "run", id: open })}>실행 {open} 보기</a>
        </>
      ),
  };
}

function StartRunForm(props: {
  readonly sources: readonly IngestSource[];
  readonly onOpenRun: (id: number) => void;
  readonly newKey?: () => string;
}) {
  const { sources, onOpenRun, newKey } = props;
  const [kg, setKg] = useState(DEFAULT_KG);
  const [sourceId, setSourceId] = useState(sources.length === 1 ? (sources[0]?.id ?? "") : "");
  const [accept, setAccept] = useState<readonly string[]>([]);
  const [problems, setProblems] = useState<StartProblems>({});
  const start = useStartRun({ newKey, onStarted: (run) => onOpenRun(run.id) });
  const source = sources.find((s) => s.id === sourceId);
  const failed = start.state.status === "error" ? start.state : undefined;
  const attached = attachIssues(failed?.issues ?? [], ["/kg", "/source_id"]);

  async function submit(): Promise<boolean> {
    const found = startProblems({ kg, sourceId }, sources);
    setProblems(found);
    if (found.kg !== undefined || found.source !== undefined) return false;
    return start.submit(startBody({ kg, sourceId, accept }));
  }

  const fieldErrors = (pointer: string, own: string | undefined): string[] => [
    ...(isText(own) ? [own] : []),
    ...(attached.byField.get(pointer) ?? []).map(fieldErrorMessage),
  ];

  return (
    <Form label="수집 실행 시작" onSubmit={submit} className="flex max-w-xl flex-col gap-4">
      <TextField
        label="KG"
        required
        value={kg}
        onChange={(event) => {
          setKg(event.target.value);
          setProblems((now) => ({ ...now, kg: undefined }));
        }}
        description="결과를 반영할 KG의 이름이나 별칭이에요. 처음에는 main이에요."
        error={fieldErrors("/kg", problems.kg)}
        mono
        spellCheck={false}
      />
      <SelectField
        label="소스"
        required
        value={sourceId}
        onChange={(value) => {
          setSourceId(value);
          setProblems((now) => ({ ...now, source: undefined }));
        }}
        options={[
          { value: "", label: "소스를 고르세요" },
          ...sources.map((s) => ({ value: s.id, label: sourceLabel(s) })),
        ]}
        error={fieldErrors("/source_id", problems.source)}
      />
      {source !== undefined && neverRan(source) && !accept.includes(FIRST_APPLY) ? (
        <Notice tone="warn">
          이 소스는 아직 실행한 적이 없어요. 새 소스의 첫 실행은 아래에서 ‘처음 적용’을 받아들여야
          KG에 적용돼요. 받아들이지 않으면 안전장치가 멈춰서 실행이 취소로 끝나요.
        </Notice>
      ) : null}
      <fieldset className="flex flex-col gap-1">
        <legend className="text-sm font-medium">받아들일 안전장치 이유</legend>
        <p className="mb-1 max-w-prose text-xs text-muted">
          안전장치는 위험해 보이는 적용을 멈춰요. 이유를 알고 받아들일 때만 체크하세요. 체크하지
          않은 이유로 멈추면 실행은 취소로 끝나요.
        </p>
        {ACCEPT_REASONS.map((reason) => (
          <Checkbox
            key={reason.code}
            checked={accept.includes(reason.code)}
            onChange={(on) => setAccept((now) => toggleReason(now, reason.code, on))}
            description={reason.help}
          >
            {reason.name}
          </Checkbox>
        ))}
      </fieldset>
      <div className="flex flex-col gap-2">
        <SubmitButton pending={start.isPending} pendingLabel="시작하는 중">
          실행 시작
        </SubmitButton>
        <ResultNotice result={failed ? startFailure(failed.error) : undefined} />
      </div>
    </Form>
  );
}

/** Starting a run is for the operator role; the others are told so, and have no form. */
function StartSection(props: {
  readonly sources: readonly IngestSource[];
  readonly permission: StartPermission;
  readonly onOpenRun: (id: number) => void;
  readonly newKey?: () => string;
}) {
  const { sources, permission, onOpenRun, newKey } = props;
  let body: ReactNode;
  if (permission === "unknown") body = <LoadingState label="권한을 확인하는 중" />;
  else if (permission === "denied") {
    body = (
      <Notice tone="warn">
        수집 실행을 시작하려면 operator 역할이 있어야 해요. operator 역할이 있는 토큰으로
        접속하세요. 역할은 서버 관리자가 정해요.
      </Notice>
    );
  } else if (sources.length === 0) {
    body = (
      <Notice>시작할 소스가 없어요. 위의 소스 목록에 소스가 생기면 여기서 시작할 수 있어요.</Notice>
    );
  } else body = <StartRunForm sources={sources} onOpenRun={onOpenRun} newKey={newKey} />;
  return (
    <Section title="실행 시작" note="소스 하나를 KG 하나에 읽어 들이는 실행을 시작해요.">
      {body}
    </Section>
  );
}

const STAGE_OPTIONS = STAGE_FILTERS.map((value) => ({
  value: value === "all" ? "" : value,
  label: stageFilterName(value),
}));

/** The filters of the list of runs. They live in the address, so a shared link shows the same list. */
function RunFilters({
  view,
  sources,
}: {
  readonly view: RunsView;
  readonly sources: readonly IngestSource[];
}) {
  const { set } = useHashParams();
  const kgs = useKgs();
  const change = (next: Partial<RunsView>): void =>
    set(runsViewParams({ ...view, ...next }), "push");
  const sourceIds = sources.map((s) => s.id);
  const kgNames = (kgs.state.data ?? []).map((k) => k.alias ?? k.kg_id);
  const kept = (current: string | undefined, known: readonly string[]) =>
    current !== undefined && !known.includes(current) ? [{ value: current, label: current }] : [];
  return (
    <div className="mb-3 flex flex-wrap items-end gap-3">
      <SelectField
        label="소스로 거르기"
        value={view.source ?? ""}
        onChange={(value) => change({ source: value === "" ? undefined : value })}
        options={[
          { value: "", label: "모든 소스" },
          ...sources.map((s) => ({ value: s.id, label: sourceLabel(s) })),
          ...kept(view.source, sourceIds),
        ]}
      />
      <SelectField
        label="KG로 거르기"
        value={view.kg ?? ""}
        onChange={(value) => change({ kg: value === "" ? undefined : value })}
        options={[
          { value: "", label: "모든 KG" },
          ...kgNames.map((name) => ({ value: name, label: name })),
          ...kept(view.kg, kgNames),
        ]}
      />
      <SelectField
        label="단계로 거르기"
        value={view.stage === "all" ? "" : view.stage}
        onChange={(value) => change({ stage: STAGE_FILTERS.find((s) => s === value) ?? "all" })}
        options={STAGE_OPTIONS}
      />
      {isFiltered(view) ? (
        <Button onClick={() => change({ source: undefined, kg: undefined, stage: "all" })}>
          거르기 지우기
        </Button>
      ) : null}
    </div>
  );
}

function RunsList(props: { readonly view: RunsView; readonly permission: StartPermission }) {
  const { view, permission } = props;
  const { set } = useHashParams();
  const pager = usePager();
  const runs = useRunList(view, pager.state.limit, pager.cursor);
  return (
    <Async
      result={runs}
      loadingLabel="실행 목록을 불러오는 중"
      names={{}}
      recover={(error) =>
        error.code === "invalid_input.cursor_invalid" ? (
          <Button onClick={pager.first}>첫 페이지로</Button>
        ) : undefined
      }
    >
      {({ runs: list, page }) => {
        if (list.length === 0) {
          return isFiltered(view) ? (
            <EmptyState
              title="조건에 맞는 실행이 없어요"
              action={
                <Button
                  onClick={() =>
                    set(runsViewParams({ source: undefined, kg: undefined, stage: "all" }), "push")
                  }
                >
                  거르기 지우기
                </Button>
              }
            >
              거르는 조건을 바꾸거나 지워 보세요.
            </EmptyState>
          ) : (
            <EmptyState title="아직 실행이 없어요">
              {permission === "allowed"
                ? "위에서 소스를 골라 실행을 시작하세요."
                : "operator 역할이 있는 사람이 실행을 시작하면 여기에 나타나요."}
            </EmptyState>
          );
        }
        const first = (pager.page - 1) * pager.state.limit + 1;
        return (
          <>
            <Table aria-label="실행 목록">
              <THead>
                <tr>
                  <Th>실행</Th>
                  <Th>소스</Th>
                  <Th>KG</Th>
                  <Th>단계</Th>
                  <Th>시작</Th>
                  <Th>걸린 시간</Th>
                </tr>
              </THead>
              <TBody>
                {list.map((run) => (
                  <Tr key={run.id}>
                    <Td>
                      <RunLink id={run.id} />
                    </Td>
                    <Td>
                      <CellCode>{run.source_id}</CellCode>
                    </Td>
                    <Td>{run.kg}</Td>
                    <Td>
                      <StageBadge stage={run.stage} />
                    </Td>
                    <Td className="whitespace-nowrap">{formatTimestamp(run.started_at)}</Td>
                    <Td className="whitespace-nowrap">{runDuration(run) ?? EMPTY_CELL}</Td>
                  </Tr>
                ))}
              </TBody>
            </Table>
            <Pagination
              page={pager.page}
              hasPrevious={pager.hasPrevious}
              hasNext={page.next_cursor != null}
              onPrevious={pager.previous}
              onNext={() => {
                if (page.next_cursor != null) pager.next(page.next_cursor);
              }}
              onFirst={pager.first}
              pageSize={pager.state.limit}
              pageSizes={PAGE_SIZES}
              onPageSize={pager.setLimit}
              summary={`${first}–${first + list.length - 1}번째 실행`}
            />
          </>
        );
      }}
    </Async>
  );
}

function RunsSection(props: {
  readonly sources: readonly IngestSource[];
  readonly permission: StartPermission;
}) {
  const { params } = useHashParams();
  const view = readRunsView(params);
  return (
    <Section
      title="실행 목록"
      note="가장 최근 실행이 맨 위에 있어요. 끝나지 않은 실행이 있으면 몇 초마다 자동으로 새로 읽어요."
    >
      <RunFilters view={view} sources={props.sources} />
      {/* A new filter is a new list: it starts at the first page. */}
      <RunsList
        key={`${view.source ?? ""}|${view.kg ?? ""}|${view.stage}`}
        view={view}
        permission={props.permission}
      />
    </Section>
  );
}

export interface RunsScreenProps {
  /** Where to go once a run is started: its own screen. */
  readonly onOpenRun: (id: number) => void;
  /** Makes the `Idempotency-Key` of a start; tests give a counter. */
  readonly newKey?: () => string;
}

/** The sources, a form to start a run of one, and the runs there have been. */
export function RunsScreen({ onOpenRun, newKey }: RunsScreenProps) {
  useScreenTitle(titleOf("수집 실행"));
  const sources = useSources();
  const permission = useStartPermission();
  const known = sources.state.data ?? [];
  // A server that does not ingest says so once, above: the list of runs would only say it again.
  const notIngesting =
    sources.state.status === "error" && sources.state.error.code === "server.ingest_disabled";
  return (
    <>
      <PageHeader
        title="수집 실행"
        subtitle="소스에서 데이터를 읽어 KG에 반영하는 실행을 시작하고, 진행을 지켜봐요."
      />
      <Async result={sources} loadingLabel="소스를 불러오는 중" names={{}}>
        {(list) => (
          <>
            <SourcesSection sources={list} />
            <StartSection
              sources={list}
              permission={permission}
              onOpenRun={onOpenRun}
              newKey={newKey}
            />
          </>
        )}
      </Async>
      {notIngesting ? null : <RunsSection sources={known} permission={permission} />}
    </>
  );
}
