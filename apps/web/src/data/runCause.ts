/**
 * Why a run ended as it did and which lines it could not read, as the screen says it (ADR-0238, ADR-0250). Both are made by the server once for every reader:
 * the screen draws what it is given and decides nothing about who may read it. Pure functions.
 */
import type { SyncRun, SyncRunLineSamples, SyncRunReport } from "../api";

/** The cause of the end of a run: the words, or that there are words the caller may not read. */
export type CauseView =
  | { readonly kind: "text"; readonly text: string; readonly code: string | null }
  | { readonly kind: "hidden"; readonly code: string | null };

/** The cause of the end of a run; undefined when the run has none (it did not fail, or ended before the cause was kept). */
export function endCause(run: Pick<SyncRun, "end">): CauseView | undefined {
  const cause = run.end?.cause;
  if (!cause) return undefined;
  if (cause.shown && cause.text !== null)
    return { kind: "text", text: cause.text, code: cause.code };
  return { kind: "hidden", code: cause.code };
}

/** One line of a dataset that could not be read. */
export interface UnreadableLine {
  readonly line: number;
  readonly where?: string;
  readonly column?: string;
  readonly code: string;
  readonly text: string;
}

/** The lines of one dataset that could not be read: how many there were, the first ones the run kept and whether the caller may read them. */
export interface UnreadableDataset {
  readonly dataset: string;
  readonly unreadable: number;
  readonly shown: boolean;
  readonly lines: readonly UnreadableLine[];
}

function linesOf(samples: SyncRunLineSamples): UnreadableLine[] {
  return samples.items.map((it) => ({
    line: it.line,
    where: it.where,
    column: it.column,
    code: it.code,
    text: it.text,
  }));
}

/** The datasets of the report that had lines that could not be read, with the first of them; a dataset with none is left out. */
export function unreadableDatasets(report: SyncRunReport): UnreadableDataset[] {
  const out: UnreadableDataset[] = [];
  for (const d of report.datasets) {
    if (d.unreadable <= 0) continue;
    const samples = d.samples;
    out.push({
      dataset: d.dataset,
      unreadable: d.unreadable,
      shown: samples?.shown ?? false,
      lines: samples?.shown ? linesOf(samples) : [],
    });
  }
  return out;
}
