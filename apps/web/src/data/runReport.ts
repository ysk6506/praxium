/**
 * The report of a run as the screen shows it (ADR-0135, ADR-0140): counts and codes of what the run did, in plain
 * Korean. The report holds numbers and codes only, never a value of the source. Pure functions; the labels are the
 * only place the report's field names are turned into words.
 */
import type { SyncRunReport, SyncRunReportDataset, SyncRunReportTally } from "../api";

export interface ReportRow {
  /** The name of the field in the report, kept for whoever looks the number up in the API. */
  readonly key: string;
  readonly label: string;
  readonly value: number;
}

export interface ReportGroup {
  readonly id: string;
  readonly title: string;
  readonly rows: readonly ReportRow[];
}

type Fields = readonly (readonly [key: string, label: string])[];

const COVERAGE: Fields = [
  ["complete", "끝까지 읽은 데이터셋"],
  ["seen_only", "보인 것만 읽은 데이터셋"],
  ["incomplete", "불완전한 데이터셋"],
];

const IDENTIFY: Fields = [
  ["bound", "기존 객체에 붙은 레코드"],
  ["new_objects", "새 객체"],
  ["new_keys", "새 식별 키"],
  ["dropped", "버려진 레코드"],
  ["unresolved", "풀리지 않은 참조"],
  ["lost_claims", "잃은 식별 주장"],
  ["left", "살펴보지 못한 참조"],
  ["unsettled", "정하지 못한 쌍"],
];

const EXPAND: Fields = [
  ["everything", "전체를 다시 식별한 레코드"],
  ["old_objects", "다시 계산할 기존 객체"],
  ["expand_retiring_new", "새로 퇴역 후보가 된 객체"],
];

const RECOMPUTE: Fields = [
  ["objects", "계산한 객체"],
  ["recompute_retiring_all", "퇴역 후보 객체(이미 퇴역한 것 포함)"],
  ["empty", "빈 객체"],
  ["left", "계산하지 않고 둔 객체"],
  ["too_many", "줄이 너무 많은 객체"],
  ["unreadable", "읽을 수 없는 레코드"],
  ["isolated", "격리된 객체"],
  ["multi_source_attributes", "두 소스 이상이 값을 준 속성"],
  ["decided_by_source_id", "순위가 같아 소스 ID로 정한 속성"],
];

const LINKS: Fields = [
  ["links", "만든 링크"],
  ["missing", "대상이 없는 링크"],
  ["ambiguous", "대상이 여럿인 링크"],
  ["conflicts", "충돌한 링크"],
  ["lost", "잃은 링크"],
];

const ISOLATE: Fields = [
  ["idents", "격리한 식별자"],
  ["missing", "대상이 없어 격리한 링크"],
  ["retiring", "퇴역하는 객체의 링크"],
  ["cardinality", "차수를 어겨 격리한 링크"],
];

const DIFF: Fields = [
  ["rows", "차이의 줄 수"],
  ["chunks", "적용 청크 수"],
  ["retired_objects", "닫는 객체 수"],
];

function rowsOf(source: object, fields: Fields): ReportRow[] {
  const values = source as Readonly<Record<string, unknown>>;
  return fields.map(([key, label]) => {
    const value = values[key];
    return { key, label, value: typeof value === "number" ? value : 0 };
  });
}

/** The counts of the steps of a run, a group for each step. */
export function reportGroups(report: SyncRunReport): ReportGroup[] {
  return [
    { id: "coverage", title: "읽은 범위", rows: rowsOf(report.coverage, COVERAGE) },
    { id: "identify", title: "식별", rows: rowsOf(report.identify, IDENTIFY) },
    { id: "expand", title: "다시 볼 범위", rows: rowsOf(report.expand, EXPAND) },
    { id: "recompute", title: "객체 계산", rows: rowsOf(report.recompute, RECOMPUTE) },
    { id: "links", title: "링크 계산", rows: rowsOf(report.links, LINKS) },
    { id: "isolate", title: "격리", rows: rowsOf(report.isolate, ISOLATE) },
    { id: "diff", title: "KG에 낼 차이", rows: rowsOf(report.diff, DIFF) },
  ];
}

/** The columns of the table of datasets: what the run received of each and what the comparison made of it. */
export const DATASET_COLUMNS = [
  ["pages", "페이지"],
  ["records", "읽은 레코드"],
  ["unreadable", "읽지 못함"],
  ["skipped", "걸러짐"],
  ["added", "추가"],
  ["modified", "변경"],
  ["unchanged", "그대로"],
  ["deleted", "삭제"],
  ["unseen", "안 보임"],
  ["returned", "다시 보임"],
  ["duplicates", "중복"],
  ["released", "풀림"],
] as const satisfies readonly (readonly [keyof SyncRunReportDataset, string])[];

const COVERAGE_NAMES: Readonly<Record<string, string>> = {
  complete: "끝까지 읽음",
  seen_only: "보인 것만",
  incomplete: "불완전",
};

/** How much of a dataset was read; a value the table does not know is shown as it came. */
export const coverageName = (coverage: string): string => named(COVERAGE_NAMES, coverage);

export interface DatasetRow {
  readonly dataset: string;
  readonly coverage: string;
  /** The numbers in the order of `DATASET_COLUMNS`. */
  readonly counts: readonly number[];
}

export function datasetRows(report: SyncRunReport): DatasetRow[] {
  return report.datasets.map((d) => ({
    dataset: d.dataset,
    coverage: coverageName(d.coverage),
    counts: DATASET_COLUMNS.map(([key]) => d[key]),
  }));
}

const CHANGE_NAMES: Readonly<Record<string, string>> = {
  added: "추가",
  changed: "변경",
  retired: "퇴역",
};

const KIND_NAMES: Readonly<Record<string, string>> = {
  object: "객체",
  key: "식별 키",
  link: "링크",
  identifier: "식별자",
};

const named = (names: Readonly<Record<string, string>>, code: string): string =>
  Object.hasOwn(names, code) ? (names[code] ?? code) : code;

/** One line of the difference by kind, type and change, with the kind and the change in words when the table knows them. */
export type TallyRow = SyncRunReportTally & {
  readonly kindName: string;
  readonly changeName: string;
};

export function tallyRows(report: SyncRunReport): TallyRow[] {
  return report.diff.tally.map((t) => ({
    ...t,
    kindName: named(KIND_NAMES, t.kind),
    changeName: named(CHANGE_NAMES, t.change),
  }));
}

const WARNING_NAMES: Readonly<Record<string, string>> = {
  identify_unsettled: "찾기가 한도에서 멈춰 정하지 못한 쌍이 있습니다",
  identify_left: "계획이 없는 소스의 참조를 살펴보지 못했습니다",
  recompute_left: "줄이 너무 많거나 읽을 수 없어 계산하지 않고 둔 객체가 있습니다",
};

/** A warning code in words when the table knows it; the code itself otherwise. */
export const warningName = (code: string): string => named(WARNING_NAMES, code);

/** Whether the run has reported anything yet: the report is empty until the first step writes it. */
export const hasReported = (report: SyncRunReport): boolean => report.at !== "";
