import type { ReactNode } from "react";
import {
  DATASET_COLUMNS,
  datasetRows,
  formatCount,
  formatTimestamp,
  hasReported,
  reportGroups,
  type SyncRunReport,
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
      <TallyTable report={report} />
      <ProblemsAndWarnings report={report} />
    </div>
  );
}
