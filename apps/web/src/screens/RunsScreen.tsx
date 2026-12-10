import {
  EMPTY_CELL,
  formatTimestamp,
  type IngestSource,
  isFiltered,
  PAGE_SIZES,
  type RunsView,
  readRunsView,
  runDuration,
  runsViewParams,
  STAGE_FILTERS,
  type StartPermission,
  type SyncRun,
  sourceLabel,
  stageFilterName,
  titleOf,
  useHashParams,
  useKgs,
  usePager,
  useRunList,
  useScreenTitle,
  useSources,
  useStartPermission,
} from "../data";
import {
  Badge,
  Button,
  EmptyState,
  PageHeader,
  Pagination,
  Section,
  SelectField,
  Table,
  TBody,
  Td,
  THead,
  Th,
  Tr,
} from "../ui";
import { Async } from "./Async";
import { CellCode, RunLink, StageBadge } from "./RunParts";
import { StartSection } from "./StartRun";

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
      note="정의에 있는 소스입니다. 열려 있는 실행이 있으면 이 표를 몇 초마다 자동으로 새로 읽습니다."
    >
      {sources.length === 0 ? (
        <EmptyState title="소스가 없습니다">
          정의에 소스와 매핑이 있어야 수집을 시작할 수 있습니다. 정의를 올린 뒤에 이 화면을 다시
          여십시오.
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
        label="소스로 필터링"
        value={view.source ?? ""}
        onChange={(value) => change({ source: value === "" ? undefined : value })}
        options={[
          { value: "", label: "모든 소스" },
          ...sources.map((s) => ({ value: s.id, label: sourceLabel(s) })),
          ...kept(view.source, sourceIds),
        ]}
      />
      <SelectField
        label="KG로 필터링"
        value={view.kg ?? ""}
        onChange={(value) => change({ kg: value === "" ? undefined : value })}
        options={[
          { value: "", label: "모든 KG" },
          ...kgNames.map((name) => ({ value: name, label: name })),
          ...kept(view.kg, kgNames),
        ]}
      />
      <SelectField
        label="단계로 필터링"
        value={view.stage === "all" ? "" : view.stage}
        onChange={(value) => change({ stage: STAGE_FILTERS.find((s) => s === value) ?? "all" })}
        options={STAGE_OPTIONS}
      />
      {isFiltered(view) ? (
        <Button onClick={() => change({ source: undefined, kg: undefined, stage: "all" })}>
          필터링 지우기
        </Button>
      ) : null}
    </div>
  );
}

/** What the list says when it has no run: no run yet, or no run for the filters. */
function NoRuns(props: { readonly view: RunsView; readonly permission: StartPermission }) {
  const { set } = useHashParams();
  if (!isFiltered(props.view)) {
    return (
      <EmptyState title="아직 실행이 없습니다">
        {props.permission === "allowed"
          ? "위에서 소스를 골라 실행을 시작하십시오."
          : "operator 역할이 있는 사람이 실행을 시작하면 여기에 나타납니다."}
      </EmptyState>
    );
  }
  return (
    <EmptyState
      title="조건에 맞는 실행이 없습니다"
      action={
        <Button
          onClick={() =>
            set(runsViewParams({ source: undefined, kg: undefined, stage: "all" }), "push")
          }
        >
          필터링 지우기
        </Button>
      }
    >
      필터링 조건을 바꾸거나 지우십시오.
    </EmptyState>
  );
}

function RunsTable({ runs }: { readonly runs: readonly SyncRun[] }) {
  return (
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
        {runs.map((run) => (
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
  );
}

function RunsList(props: { readonly view: RunsView; readonly permission: StartPermission }) {
  const pager = usePager();
  const runs = useRunList(props.view, pager.state.limit, pager.cursor);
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
        if (list.length === 0) return <NoRuns view={props.view} permission={props.permission} />;
        const first = (pager.page - 1) * pager.state.limit + 1;
        return (
          <>
            <RunsTable runs={list} />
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
      note="가장 최근 실행이 맨 위에 있습니다. 끝나지 않은 실행이 있으면 몇 초마다 자동으로 새로 읽습니다."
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
    sources.state.status === "error" &&
    sources.state.error.code === "server.feature_disabled" &&
    sources.state.error.params?.feature === "source_ingestion";
  return (
    <>
      <PageHeader
        title="수집 실행"
        subtitle="소스에서 데이터를 읽어 KG에 반영하는 실행을 시작하고, 진행을 확인합니다."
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
