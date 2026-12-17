/**
 * What the run screen says of how a run ended and what it could not read. The server makes all of it once for every reader (ADR-0238, ADR-0250), including who
 * may read the words: the screen draws what it is given, and decides nothing about the words or about who may read them. It only names the codes.
 */
import type { SyncRunLineSamples, SyncRunReport, SyncRunWarning } from "../api";

/** A dataset the server gave the lines that could not be read for (the report leaves `samples` out of a dataset with none). */
export interface SampledDataset {
  readonly dataset: string;
  readonly unreadable: number;
  readonly samples: SyncRunLineSamples;
}

/** The datasets of the report that have samples, in the order of the report. */
export function sampledDatasets(report: SyncRunReport): SampledDataset[] {
  return report.datasets.flatMap((d) =>
    d.samples ? [{ dataset: d.dataset, unreadable: d.unreadable, samples: d.samples }] : [],
  );
}

const WARNING_NAMES: Readonly<Record<string, string>> = {
  graph_copy_failed: "FalkorDB로 복사하지 못했습니다. 다음 실행이 그래프를 따라잡습니다.",
  values_not_sent:
    "앞 단계에서 받은 값 일부를 다음 요청에 보내지 못해, 이 데이터셋은 소스가 가진 전부가 아닙니다.",
  rate_reduced:
    "소스가 요청이 많다고 알려 와 읽는 속도를 줄였습니다. 데이터는 끝까지 읽었고, 그만큼 실행이 느렸습니다.",
};

/** What a warning of a run is about, in words; the code itself for one that has no words yet. */
export function runWarningName(warning: Pick<SyncRunWarning, "code">): string {
  return WARNING_NAMES[warning.code] ?? warning.code;
}
