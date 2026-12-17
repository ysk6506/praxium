/**
 * The reads of the problem list of the run screen (ADR-0148 decision 10, ADR-0154, ADR-0161): the first page of the
 * problems of the run's source, the pages "more" adds one at a time, and whether the source has a run newer than the
 * one on the screen.
 *
 * The list is read when the screen opens and once more when the run is over. It is not part of the repeated reads
 * of a run that goes on (`runsHooks.ts`): the problems change in the step after the apply, and reading them every few
 * seconds would only show a list that is not settled.
 */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  createClient,
  listRecordProblems,
  listSyncRuns,
  type RecordProblem,
  type Requester,
  type SyncRun,
} from "../api";
import { useToken } from "./connection";
import { describeError, type ErrorView } from "./errors";
import { runNo } from "./router";
import { collectProblems, newProblems, PROBLEM_PAGE_SIZE, problemQuery } from "./runProblems";
import { runsQuery } from "./runs";
import { type AsyncResult, useAsync } from "./useAsync";

/** Where the problems are: the KG and the source of the run. */
export interface ProblemTarget {
  readonly kg: string;
  readonly sourceId: string;
}

/** One page of the problems as the server gave it. */
export interface ProblemPage {
  readonly rows: readonly RecordProblem[];
  /** How many problems the source has; the server counts them on the first page only, so it is `null` after. */
  readonly total: number | null;
  /** Where the next page starts; nothing when this is the last. */
  readonly next: string | null;
  readonly truncated: boolean;
  readonly reason: string | null;
}

/** Read one page of the problems of a source, as the kind filter and the cursor say. */
export async function readProblemPage(
  client: Requester,
  target: ProblemTarget,
  kind: string | undefined,
  cursor: string | undefined,
): Promise<ProblemPage> {
  const answer = await listRecordProblems(client, {
    path: { kg: target.kg, source_id: target.sourceId },
    query: problemQuery(kind, { limit: PROBLEM_PAGE_SIZE, cursor }),
  });
  const done = answer.meta.result_complete;
  return {
    rows: answer.data,
    total: done.total,
    next: done.next_cursor,
    truncated: done.truncated,
    reason: done.reason,
  };
}

/** How the read of the next page stands. */
export type MoreState =
  | { readonly status: "idle" }
  | { readonly status: "loading" }
  | { readonly status: "error"; readonly error: ErrorView };

/** The pages "more" read, kept with the first page they follow: a new first page starts the list over. */
interface Extra {
  readonly after: ProblemPage | undefined;
  readonly pages: readonly ProblemPage[];
  /** How many lines the last page added, for the screen reader. */
  readonly added: number | undefined;
  readonly more: MoreState;
}

const NO_EXTRA: Extra = { after: undefined, pages: [], added: undefined, more: { status: "idle" } };

export interface RecordProblems {
  /** The first page: its state is the state of the list (loading, ready, failed). */
  readonly first: AsyncResult<ProblemPage>;
  /** The lines of every page read, in the server's order, each once. */
  readonly rows: readonly RecordProblem[];
  /** The page the list ends with: where "more" goes on, whether the server gave it all. */
  readonly last: ProblemPage | undefined;
  readonly more: MoreState;
  /** Read the next page and add its lines. Nothing while one is being read or when there is no next page. */
  readonly loadMore: () => void;
  /** How many lines the last "more" added; nothing before the first. */
  readonly added: number | undefined;
}

/** Read again once, without showing `loading`, when `settled` turns true: the run is over and its problems are final. */
function useRefreshWhenSettled(settled: boolean, refresh: () => void): void {
  const was = useRef(settled);
  useEffect(() => {
    if (settled && !was.current) refresh();
    was.current = settled;
  }, [settled, refresh]);
}

/**
 * The problems of the source of a run. The first page is read when the list is shown and again, in the quiet way,
 * when the run turns over; `loadMore` adds the next page with the cursor the last one gave. A change of the kind
 * filter is a new list (the screen gives it a new key), so the cursors of the old one are gone.
 */
export function useRecordProblems(
  target: ProblemTarget | undefined,
  kind: string | undefined,
  settled: boolean,
): RecordProblems {
  const kg = target?.kg;
  const sourceId = target?.sourceId;
  const token = useToken();
  const load = useCallback(
    async (client: Requester): Promise<ProblemPage> =>
      readProblemPage(client, { kg: kg ?? "", sourceId: sourceId ?? "" }, kind, undefined),
    [kg, sourceId, kind],
  );
  const first = useAsync(load, kg !== undefined && sourceId !== undefined);
  useRefreshWhenSettled(settled, first.refresh);

  const [extra, setExtra] = useState<Extra>(NO_EXTRA);
  const busy = useRef(false);
  const stop = useRef<AbortController | undefined>(undefined);
  useEffect(() => () => stop.current?.abort(), []);

  const base = first.state.data;
  // The pages read belong to the first page they followed; a first page read again starts the list over.
  const own = extra.after === base ? extra : NO_EXTRA;
  const last = own.pages[own.pages.length - 1] ?? base;
  const rows = useMemo(
    () => (base === undefined ? [] : collectProblems([base.rows, ...own.pages.map((p) => p.rows)])),
    [base, own.pages],
  );

  const next = last?.next ?? null;
  const loadMore = useCallback(() => {
    if (busy.current || base === undefined || next === null || kg === undefined) return;
    if (sourceId === undefined) return;
    busy.current = true;
    const controller = new AbortController();
    stop.current = controller;
    setExtra((now) => ({
      ...(now.after === base ? now : NO_EXTRA),
      after: base,
      more: { status: "loading" },
    }));
    const client = createClient({ token, signal: controller.signal });
    readProblemPage(client, { kg, sourceId }, kind, next)
      .then((page) => {
        busy.current = false;
        if (controller.signal.aborted) return;
        setExtra((now) => {
          const before = now.after === base ? now.pages : [];
          const shown = collectProblems([base.rows, ...before.map((p) => p.rows)]);
          return {
            after: base,
            pages: [...before, page],
            added: newProblems(shown, page.rows).length,
            more: { status: "idle" },
          };
        });
      })
      .catch((error: unknown) => {
        busy.current = false;
        if (controller.signal.aborted) return;
        setExtra((now) => ({
          ...(now.after === base ? now : NO_EXTRA),
          after: base,
          more: { status: "error", error: describeError(error) },
        }));
      });
  }, [base, next, kg, sourceId, kind, token]);

  return { first, rows, last, more: own.more, loadMore, added: own.added };
}

/**
 * The id of a run of this source and KG newer than the run on the screen, when there is one. The problems the KG
 * holds are the newest run's, so a run that is not the newest shows a list that may have changed since. A read that
 * fails says nothing: the screen then does not claim the run is the newest.
 */
export function useNewerRun(
  run: Pick<SyncRun, "id" | "kg" | "source_id">,
  settled: boolean,
): string | undefined {
  const { id, kg, source_id: sourceId } = run;
  const load = useCallback(
    async (client: Requester): Promise<string | null> => {
      const answer = await listSyncRuns(client, {
        query: runsQuery({ kg, source: sourceId, stage: "all" }, { limit: 1 }),
      });
      const newest = answer.data[0];
      return newest !== undefined && runNo(newest.id) > runNo(id) ? newest.id : null;
    },
    [id, kg, sourceId],
  );
  const read = useAsync(load, kg !== "" && sourceId !== "");
  useRefreshWhenSettled(settled, read.refresh);
  return read.state.status === "ready" ? (read.state.data ?? undefined) : undefined;
}
