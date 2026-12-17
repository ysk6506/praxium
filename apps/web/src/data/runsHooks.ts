/**
 * The reads and writes of the run screen (ADR-0135, ADR-0140): the sources, the runs, one run, who may start, and the
 * start and the cancel. A run that is not over is read again every few seconds until it is (`useAsync`'s `poll`; a
 * hidden tab waits). A start or a cancel tells the reads of the sources and the runs to read again at once.
 */
import { useCallback, useEffect, useRef, useState } from "react";
import {
  type AllowedAction,
  cancelSyncRun,
  confirmSyncRun,
  discardSyncRun,
  getSyncRun,
  getToken,
  type IngestSource,
  listSources,
  listSyncRuns,
  type PageComplete,
  type Requester,
  rerunSyncRun,
  type SyncRun,
  type SyncRunStart,
  startSyncRun,
} from "../api";
import { MAX_PAGE } from "./catalog";
import {
  canStartRuns,
  hasOpenRun,
  isRunOver,
  RUN_POLL_MS,
  type RunsView,
  runsQuery,
  stageChangeMessage,
} from "./runs";
import { type RefreshableResult, useAsync } from "./useAsync";
import { type Mutation, useMutation } from "./useMutation";

/** The topic a start or a cancel invalidates: every read of the sources and the runs reads again. */
export const TOPIC_RUNS = "sync-runs";

/** The sources of the definitions with the run each had last. Read again while one of those runs is not over. */
export function useSources(): RefreshableResult<readonly IngestSource[]> {
  const load = useCallback(
    async (client: Requester): Promise<readonly IngestSource[]> =>
      (await listSources(client, { query: { limit: MAX_PAGE } })).data,
    [],
  );
  return useAsync(load, true, {
    refreshOn: [TOPIC_RUNS],
    poll: {
      intervalMs: RUN_POLL_MS,
      until: (sources) => !hasOpenRun(sources.flatMap((s) => (s.last_run ? [s.last_run] : []))),
    },
  });
}

export interface RunPage {
  readonly runs: readonly SyncRun[];
  readonly page: PageComplete;
}

/** One page of the runs, newest first, as the view filters them. Read again while the page has a run that is not over. */
export function useRunList(
  view: RunsView,
  limit: number,
  cursor: string | undefined,
): RefreshableResult<RunPage> {
  const { kg, source, stage } = view;
  const load = useCallback(
    async (client: Requester): Promise<RunPage> => {
      const answer = await listSyncRuns(client, {
        query: runsQuery({ kg, source, stage }, { limit, cursor }),
      });
      return { runs: answer.data, page: answer.meta.result_complete };
    },
    [kg, source, stage, limit, cursor],
  );
  return useAsync(load, true, {
    refreshOn: [TOPIC_RUNS],
    poll: { intervalMs: RUN_POLL_MS, until: (answer) => !hasOpenRun(answer.runs) },
  });
}

export interface RunDetail {
  readonly run: SyncRun;
  /** What the caller may do with the run now (`meta.allowed_actions`). */
  readonly actions: readonly AllowedAction[];
}

/** One run. Read again until it is over. */
export function useRun(id: string): RefreshableResult<RunDetail> {
  const load = useCallback(
    async (client: Requester): Promise<RunDetail> => {
      const answer = await getSyncRun(client, { path: { run_id: id } });
      return { run: answer.data, actions: answer.meta.allowed_actions };
    },
    [id],
  );
  return useAsync(load, true, {
    refreshOn: [TOPIC_RUNS],
    poll: { intervalMs: RUN_POLL_MS, until: (answer) => isRunOver(answer.run.stage) },
  });
}

/** Whether the caller may start and cancel runs: not known yet, yes, or no (a failed read counts as no). */
export type StartPermission = "unknown" | "allowed" | "denied";

export function useStartPermission(): StartPermission {
  const load = useCallback(async (client: Requester): Promise<readonly string[]> => {
    const answer = await getToken(client, { path: { token_id: "current" } });
    return answer.data.subject?.roles ?? [];
  }, []);
  const { state } = useAsync(load);
  if (state.status === "error") return "denied";
  if (state.status === "loading" || state.data === undefined) return "unknown";
  return canStartRuns(state.data) ? "allowed" : "denied";
}

export interface RunWriteOptions {
  /** Makes the `Idempotency-Key`; tests give a counter. */
  readonly newKey?: () => string;
}

/** The start of a run. A success hands the run to `onStarted`, and the reads of the runs read again. */
export function useStartRun(
  options: RunWriteOptions & { readonly onStarted?: (run: SyncRun) => void } = {},
): Mutation<SyncRunStart, SyncRun> {
  const { newKey, onStarted } = options;
  return useMutation<SyncRunStart, SyncRun>({
    run: async (client, body, context) =>
      (
        await startSyncRun(client, {
          headers: { "Idempotency-Key": context.idempotencyKey },
          body,
        })
      ).data,
    newKey,
    invalidates: [TOPIC_RUNS],
    onSuccess: (run) => onStarted?.(run),
  });
}

/** The cancel of a run, given its number: the answer is 202, the ask is kept, and the run goes on until it may stop. */
export function useCancelRun(options: RunWriteOptions = {}): Mutation<string, SyncRun> {
  return useMutation<string, SyncRun>({
    run: async (client, runId, context) =>
      (
        await cancelSyncRun(client, {
          path: { run_id: runId },
          headers: { "Idempotency-Key": context.idempotencyKey },
        })
      ).data,
    newKey: options.newKey,
    invalidates: [TOPIC_RUNS],
  });
}

/** A run that is over, run again with the same KG, source and way of applying: the answer is the new run (202). */
export function useRerunRun(
  options: RunWriteOptions & { readonly onStarted?: (run: SyncRun) => void } = {},
): Mutation<string, SyncRun> {
  return useMutation<string, SyncRun>({
    run: async (client, runId, context) =>
      (
        await rerunSyncRun(client, {
          path: { run_id: runId },
          headers: { "Idempotency-Key": context.idempotencyKey },
          body: {},
        })
      ).data,
    newKey: options.newKey,
    invalidates: [TOPIC_RUNS],
    onSuccess: (run) => options.onStarted?.(run),
  });
}

/**
 * The answer to a run that waits for its review (REQ-449): `confirm` applies the difference shown to the KG, `discard`
 * drops the run without applying it. The answer is the run as it stands; a confirm that finds the difference changed
 * leaves the run waiting again, with `review.changed` set.
 */
export function useReviewRun(
  verb: "confirm" | "discard",
  options: RunWriteOptions = {},
): Mutation<string, SyncRun> {
  const send = verb === "confirm" ? confirmSyncRun : discardSyncRun;
  return useMutation<string, SyncRun>({
    run: async (client, runId, context) =>
      (
        await send(client, {
          path: { run_id: runId },
          headers: { "Idempotency-Key": context.idempotencyKey },
        })
      ).data,
    newKey: options.newKey,
    invalidates: [TOPIC_RUNS],
  });
}

/**
 * What to say to a screen reader when the stage of a run changes: nothing for the first stage seen, then a sentence for
 * each change. A run that is another one starts over.
 */
export function useStageAnnouncement(id: string | undefined, stage: string | undefined): string {
  const [message, setMessage] = useState("");
  const seen = useRef<{ readonly id: string; readonly stage: string } | undefined>(undefined);
  useEffect(() => {
    if (id === undefined || stage === undefined) return;
    const before = seen.current;
    seen.current = { id, stage };
    if (before !== undefined && before.id === id && before.stage !== stage) {
      setMessage(stageChangeMessage(id, before.stage, stage));
    }
  }, [id, stage]);
  return message;
}
