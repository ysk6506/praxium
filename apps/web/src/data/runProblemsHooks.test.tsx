// @vitest-environment happy-dom

import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fakeApi, problem, type Reply } from "../test-support/fake-api";
import { renderHook } from "../test-support/render";
import { connection } from "./connection";
import { PROBLEM_PAGE_SIZE } from "./runProblems";
import { type ProblemTarget, useNewerRun, useRecordProblems } from "./runProblemsHooks";
import { RUN_POLL_MS } from "./runs";

beforeEach(() => {
  vi.useFakeTimers();
  connection.setToken("tok");
});

afterEach(() => {
  vi.useRealTimers();
  connection.clear();
});

/** Let the timers run for `ms` and the answers of the fake API settle. */
async function wait(ms: number): Promise<void> {
  for (let done = 0; done === 0 || done < ms; done += 50) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(Math.min(50, ms - done));
    });
  }
}

const PATH = "GET /v1/kgs/main/sources/src_a/record-problems";
const target: ProblemTarget = { kg: "main", sourceId: "src_a" };

const line = (key: string, patch: Record<string, unknown> = {}) => ({
  kind: "source_conflict",
  dataset: "ds_servers",
  key,
  field: "name",
  reason: `attribute name of ${key} lost`,
  ...patch,
});

const page = (
  rows: unknown[],
  extra: {
    total?: number | null;
    next?: string | null;
    truncated?: boolean;
    reason?: string | null;
  } = {},
): Reply => ({
  body: {
    data: rows,
    meta: {
      trace_id: "tr",
      result_complete: {
        total: extra.total === undefined ? null : extra.total,
        returned: rows.length,
        truncated: extra.truncated ?? false,
        reason: extra.reason ?? null,
        next_cursor: extra.next ?? null,
      },
    },
  },
});

const keys = (rows: readonly { key: string }[]): string[] => rows.map((row) => row.key);

describe("[REQ-779] the problems of the source are read a page at a time", () => {
  it("asks the first page for the size set, with no filter and no cursor, and gives the whole count", async () => {
    const api = fakeApi({ [PATH]: page([line("A"), line("B")], { total: 2 }) });
    const hook = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    expect(api.asked).toHaveLength(1);
    expect(api.asked[0]?.path).toBe("/v1/kgs/main/sources/src_a/record-problems");
    expect(api.asked[0]?.search).toBe(`?limit=${PROBLEM_PAGE_SIZE}`);
    const list = hook.result.current;
    expect(list.first.state.status).toBe("ready");
    expect(keys(list.rows)).toEqual(["A", "B"]);
    expect(list.first.state.data?.total).toBe(2);
    expect(list.last?.next).toBeNull();
    expect(list.more).toEqual({ status: "idle" });
    expect(list.added).toBeUndefined();
    await hook.unmount();
    api.restore();
  });

  it("puts the kind in the filter, and escapes a KG and a source whose names need it", async () => {
    const api = fakeApi({
      "GET /v1/kgs/a%20b%2Fc/sources/s%3F1/record-problems": page([], { total: 0 }),
    });
    const hook = await renderHook(() =>
      useRecordProblems({ kg: "a b/c", sourceId: "s?1" }, "cell_error", true),
    );
    await wait(0);
    expect(api.asked[0]?.search).toBe("?limit=50&filter[kind][equals]=cell_error");
    expect(hook.result.current.rows).toEqual([]);
    await hook.unmount();
    api.restore();
  });

  it("adds the next page with the cursor the last one gave, and keeps the count of the first", async () => {
    const api = fakeApi({
      [PATH]: () => {
        const cursor = api.asked.at(-1)?.search.includes("cursor=c1");
        return cursor
          ? page([line("C"), line("D")], { next: "c2" })
          : page([line("A"), line("B")], { total: 4, next: "c1" });
      },
    });
    const hook = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    await act(async () => hook.result.current.loadMore());
    await wait(0);
    expect(api.asked[1]?.search).toBe("?limit=50&cursor=c1");
    const list = hook.result.current;
    expect(keys(list.rows)).toEqual(["A", "B", "C", "D"]);
    expect(list.added).toBe(2);
    expect(list.first.state.data?.total).toBe(4);
    expect(list.last?.next).toBe("c2");
    expect(list.last?.total).toBeNull();
    await hook.unmount();
    api.restore();
  });

  it("shows a line a later page repeats once, and says how many lines it really added", async () => {
    const api = fakeApi({
      [PATH]: () =>
        api.asked.at(-1)?.search.includes("cursor=c1")
          ? page([line("B"), line("C")])
          : page([line("A"), line("B")], { total: 3, next: "c1" }),
    });
    const hook = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    await act(async () => hook.result.current.loadMore());
    await wait(0);
    expect(keys(hook.result.current.rows)).toEqual(["A", "B", "C"]);
    expect(hook.result.current.added).toBe(1);
    expect(hook.result.current.last?.next).toBeNull();
    await hook.unmount();
    api.restore();
  });

  it("adds nothing when a page is only lines already shown", async () => {
    const api = fakeApi({
      [PATH]: () =>
        api.asked.at(-1)?.search.includes("cursor=c1")
          ? page([line("A")])
          : page([line("A")], { total: 1, next: "c1" }),
    });
    const hook = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    await act(async () => hook.result.current.loadMore());
    await wait(0);
    expect(keys(hook.result.current.rows)).toEqual(["A"]);
    expect(hook.result.current.added).toBe(0);
    await hook.unmount();
    api.restore();
  });

  it("reads nothing more when there is no next page, and one page at a time when asked twice", async () => {
    const api = fakeApi({ [PATH]: page([line("A")], { total: 1 }) });
    const hook = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    await act(async () => hook.result.current.loadMore());
    await wait(0);
    expect(api.asked).toHaveLength(1);
    await hook.unmount();
    api.restore();

    const again = fakeApi({
      [PATH]: () =>
        again.asked.at(-1)?.search.includes("cursor=c1")
          ? page([line("B")])
          : page([line("A")], { total: 2, next: "c1" }),
    });
    const second = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    await act(async () => {
      second.result.current.loadMore();
      second.result.current.loadMore();
    });
    await wait(0);
    expect(again.asked).toHaveLength(2);
    expect(keys(second.result.current.rows)).toEqual(["A", "B"]);
    await second.unmount();
    again.restore();
  });

  it("keeps the lines read when the next page fails, says why, and goes on after a retry", async () => {
    let failing = true;
    const api = fakeApi({
      [PATH]: () => {
        if (!api.asked.at(-1)?.search.includes("cursor=c1")) {
          return page([line("A")], { total: 2, next: "c1" });
        }
        return failing ? problem(503, "server.internal") : page([line("B")]);
      },
    });
    const hook = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    await act(async () => hook.result.current.loadMore());
    await wait(0);
    const failed = hook.result.current;
    expect(failed.more.status === "error" && failed.more.error.code).toBe("server.internal");
    expect(keys(failed.rows)).toEqual(["A"]);
    expect(failed.first.state.status).toBe("ready");
    failing = false;
    await act(async () => hook.result.current.loadMore());
    await wait(0);
    expect(hook.result.current.more).toEqual({ status: "idle" });
    expect(keys(hook.result.current.rows)).toEqual(["A", "B"]);
    await hook.unmount();
    api.restore();
  });

  it("says a failed first page and reads it again on a reload", async () => {
    let n = 0;
    const api = fakeApi({
      [PATH]: () => (++n === 1 ? problem(403, "permission.role_missing") : page([line("A")])),
    });
    const hook = await renderHook(() => useRecordProblems(target, undefined, true));
    await wait(0);
    const state = hook.result.current.first.state;
    expect(state.status === "error" && state.error.code).toBe("permission.role_missing");
    expect(hook.result.current.rows).toEqual([]);
    await act(async () => hook.result.current.first.reload());
    await wait(0);
    expect(keys(hook.result.current.rows)).toEqual(["A"]);
    await hook.unmount();
    api.restore();
  });

  it("reads nothing without a place to read", async () => {
    const api = fakeApi({ [PATH]: page([]) });
    const hook = await renderHook(() => useRecordProblems(undefined, undefined, true));
    await wait(RUN_POLL_MS);
    expect(api.asked).toHaveLength(0);
    await act(async () => hook.result.current.loadMore());
    expect(api.asked).toHaveLength(0);
    expect(hook.result.current.rows).toEqual([]);
    expect(hook.result.current.last).toBeUndefined();
    await hook.unmount();
    api.restore();
  });
});

describe("[REQ-779] the list is read when it opens and once more when the run is over", () => {
  it("does not read again every few seconds while the run is not over", async () => {
    const api = fakeApi({ [PATH]: page([line("A")], { total: 1 }) });
    const hook = await renderHook(() => useRecordProblems(target, undefined, false));
    await wait(RUN_POLL_MS * 5);
    expect(api.asked).toHaveLength(1);
    expect(hook.result.current.first.state.status).toBe("ready");
    await hook.unmount();
    api.restore();
  });

  it("reads once more, with no loading in between, when the run turns over, and not again after", async () => {
    let n = 0;
    const api = fakeApi({
      [PATH]: () => page(++n === 1 ? [line("A")] : [line("A"), line("Z")], { total: n }),
    });
    let settled = false;
    const hook = await renderHook(() => useRecordProblems(target, undefined, settled));
    await wait(0);
    expect(keys(hook.result.current.rows)).toEqual(["A"]);
    settled = true;
    await hook.rerender();
    await wait(0);
    expect(api.asked).toHaveLength(2);
    expect(keys(hook.result.current.rows)).toEqual(["A", "Z"]);
    await wait(RUN_POLL_MS * 5);
    await hook.rerender();
    expect(api.asked).toHaveLength(2);
    await hook.unmount();
    api.restore();
  });

  it("starts the list over from the first page when it is read again after pages were added", async () => {
    let round = 0;
    const api = fakeApi({
      [PATH]: () => {
        if (api.asked.at(-1)?.search.includes("cursor=c1")) return page([line("B")]);
        round += 1;
        return page(round === 1 ? [line("A")] : [line("A2")], { total: 2, next: "c1" });
      },
    });
    let settled = false;
    const hook = await renderHook(() => useRecordProblems(target, undefined, settled));
    await wait(0);
    await act(async () => hook.result.current.loadMore());
    await wait(0);
    expect(keys(hook.result.current.rows)).toEqual(["A", "B"]);
    settled = true;
    await hook.rerender();
    await wait(0);
    expect(keys(hook.result.current.rows)).toEqual(["A2"]);
    expect(hook.result.current.added).toBeUndefined();
    await hook.unmount();
    api.restore();
  });

  it("drops a page that arrives after the screen left, whether the read ends or is aborted", async () => {
    for (const ends of ["answers", "aborts"]) {
      let release: (() => void) | undefined;
      vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const reply = (body: unknown) =>
          new Response(JSON.stringify(body), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        if (!String(input).includes("cursor=")) {
          return Promise.resolve(reply(page([line("A")], { total: 2, next: "c1" }).body));
        }
        return new Promise<Response>((resolve, reject) => {
          if (ends === "aborts") {
            init?.signal?.addEventListener("abort", () =>
              reject(new DOMException("aborted", "AbortError")),
            );
          }
          release = () =>
            ends === "answers"
              ? resolve(reply(page([line("B")]).body))
              : reject(new Error("late failure"));
        });
      });
      const hook = await renderHook(() => useRecordProblems(target, undefined, true));
      await wait(0);
      await act(async () => hook.result.current.loadMore());
      expect(hook.result.current.more).toEqual({ status: "loading" });
      await hook.unmount();
      release?.();
      await wait(0);
      vi.unstubAllGlobals();
    }
  });
});

describe("[REQ-779] a run newer than the one on the screen is looked for", () => {
  const run = { id: "R-000007", kg: "main", source_id: "src_a" };
  const runs = (...ids: string[]): Reply => ({
    body: {
      data: ids.map((id) => ({ id })),
      meta: {
        trace_id: "tr",
        result_complete: {
          next_cursor: null,
          reason: null,
          returned: ids.length,
          truncated: false,
        },
      },
    },
  });

  it("asks for the newest run of this KG and source, and gives the number of one that is newer", async () => {
    const api = fakeApi({ "GET /v1/sync-runs": runs("R-000009") });
    const hook = await renderHook(() => useNewerRun(run, true));
    await wait(0);
    expect(api.asked[0]?.search).toBe(
      "?limit=1&filter[kg][equals]=main&filter[source_id][equals]=src_a",
    );
    expect(hook.result.current).toBe("R-000009");
    await hook.unmount();
    api.restore();
  });

  it("gives nothing when this run is the newest, when there is none, and when the read fails", async () => {
    for (const reply of [
      runs("R-000007"),
      runs("R-000003"),
      runs(),
      problem(500, "server.internal"),
    ]) {
      const api = fakeApi({ "GET /v1/sync-runs": reply });
      const hook = await renderHook(() => useNewerRun(run, true));
      await wait(0);
      expect(hook.result.current).toBeUndefined();
      await hook.unmount();
      api.restore();
    }
  });

  it("reads again once when the run turns over, and not at all for a run with no KG or no source", async () => {
    let n = 0;
    const api = fakeApi({ "GET /v1/sync-runs": () => runs(++n === 1 ? "R-000007" : "R-000011") });
    let settled = false;
    const hook = await renderHook(() => useNewerRun(run, settled));
    await wait(RUN_POLL_MS * 3);
    expect(api.asked).toHaveLength(1);
    expect(hook.result.current).toBeUndefined();
    settled = true;
    await hook.rerender();
    await wait(0);
    expect(hook.result.current).toBe("R-000011");
    await hook.unmount();

    const idle = await renderHook(() =>
      useNewerRun({ id: "R-000007", kg: "", source_id: "src_a" }, true),
    );
    await wait(0);
    expect(api.asked).toHaveLength(2);
    expect(idle.result.current).toBeUndefined();
    await idle.unmount();
    api.restore();
  });
});
