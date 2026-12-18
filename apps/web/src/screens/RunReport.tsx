import type { ReactNode } from "react";
import {
  DATASET_COLUMNS,
  datasetRows,
  formatCount,
  formatTimestamp,
  hasReported,
  reportGroups,
  type SampledDataset,
  type SyncRunReport,
  sampledDatasets,
  tallyRows,
  warningName,
} from "../data";
import { KeyValues, Mono, Table, TBody, Td, THead, Th, Tr } from "../ui";
import { CellCode } from "./RunParts";

function Heading({ children }: { readonly children: ReactNode }) {
  return <h3 className="mb-1 text-sm font-semibold">{children}</h3>;
}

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

function DatasetTable({ report }: { readonly report: SyncRunReport }) {
  const rows = datasetRows(report);
  if (rows.length === 0)
    return <p className="text-sm text-muted">아직 받은 데이터셋이 없습니다.</p>;
  return (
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
        {rows.map((row) => (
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
  );
}

/** The lines of a dataset that could not be read and why, as the server named them (ADR-0238). A reader who may not inspect the source is told there are some. */
function UnreadableLines({ report }: { readonly report: SyncRunReport }) {
  const sets = sampledDatasets(report);
  if (sets.length === 0) return null;
  return (
    <div>
      <Heading>읽지 못한 줄</Heading>
      <div className="flex flex-col gap-3">
        {sets.map((set) => (
          <UnreadableSet key={set.dataset} set={set} />
        ))}
      </div>
    </div>
  );
}

function UnreadableSet({ set }: { readonly set: SampledDataset }) {
  const lines = set.samples.items;
  const more = set.unreadable - lines.length;
  return (
    <div>
      <p className="mb-1 text-sm">
        <CellCode>{set.dataset}</CellCode>: {formatCount(set.unreadable)}줄을 읽지 못했습니다
      </p>
      {set.samples.shown ? (
        <>
          <Table aria-label={`${set.dataset}의 읽지 못한 줄`}>
            <THead>
              <tr>
                <Th>줄</Th>
                <Th>위치</Th>
                <Th>칼럼</Th>
                <Th>이유</Th>
              </tr>
            </THead>
            <TBody>
              {lines.map((line) => (
                <Tr key={`${line.line}/${line.where ?? ""}/${line.column ?? ""}/${line.code}`}>
                  <Td className="tabular-nums">{line.line}</Td>
                  <Td>{line.where ?? "—"}</Td>
                  <Td>{line.column ? <CellCode>{line.column}</CellCode> : "—"}</Td>
                  <Td>
                    <Mono>{line.code}</Mono> {line.text}
                  </Td>
                </Tr>
              ))}
            </TBody>
          </Table>
          {more > 0 ? (
            <p className="mt-1 text-xs text-muted">
              앞의 {formatCount(lines.length)}줄만 보여 줍니다. 나머지 {formatCount(more)}줄이 더
              있습니다.
            </p>
          ) : null}
        </>
      ) : (
        <p className="text-xs text-muted">
          읽지 못한 이유에는 소스의 낱말이 들어 있어서, 소스를 살펴볼 수 있는 역할(editor, operator,
          admin)만 볼 수 있습니다.
        </p>
      )}
    </div>
  );
}

function TallyTable({ report }: { readonly report: SyncRunReport }) {
  const rows = tallyRows(report);
  if (rows.length === 0) return null;
  return (
    <div>
      <Heading>차이의 종류별 줄 수</Heading>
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
          {rows.map((row) => (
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
  );
}

function ProblemsAndWarnings({ report }: { readonly report: SyncRunReport }) {
  const { problems, warnings } = report;
  return (
    <div>
      <Heading>문제와 경고</Heading>
      {problems.length === 0 && warnings.length === 0 ? (
        <p className="text-sm text-muted">보고된 문제나 경고가 없습니다.</p>
      ) : (
        <div className="flex flex-col gap-3">
          {problems.length > 0 ? (
            <CountList counts={problems} name={(code) => <Mono>{code}</Mono>} />
          ) : null}
          {warnings.length > 0 ? <CountList counts={warnings} name={warningName} /> : null}
        </div>
      )}
    </div>
  );
}

/** What the run reported: counts and codes of each step, never a value of the source. */
export function Report({ report }: { readonly report: SyncRunReport }) {
  if (!hasReported(report)) {
    return (
      <p className="text-sm text-muted">
        아직 보고가 없습니다. 소스에서 받기 시작하면 이 보고가 채워집니다.
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-5">
      <p className="text-xs text-muted">마지막 보고: {formatTimestamp(report.at)}</p>
      <p className="text-xs text-muted">
        아래 수는 이 실행이 다시 본 범위의 수이고 KG 전체의 합이 아닙니다. KG에 지금 남은 문제는 이
        화면의 레코드 문제 목록에서 봅니다.
      </p>
      <div className="grid gap-6 md:grid-cols-2">
        {reportGroups(report).map((group) => (
          <div key={group.id}>
            <Heading>{group.title}</Heading>
            <KeyValues items={group.rows.map((row) => [row.label, formatCount(row.value)])} />
          </div>
        ))}
      </div>
      <div>
        <Heading>데이터셋</Heading>
        <DatasetTable report={report} />
      </div>
      <UnreadableLines report={report} />
      <TallyTable report={report} />
      <ProblemsAndWarnings report={report} />
    </div>
  );
}
