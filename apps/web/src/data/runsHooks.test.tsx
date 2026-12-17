// @vitest-environment happy-dom

import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fakeApi, problem } from "../test-support/fake-api";
import { renderHook } from "../test-support/render";
import { connection } from "./connection";
import { RUN_POLL_MS } from "./runs";
import {
  useCancelRun,
  useRun,
  useRunList,
  useSources,
  useStageAnnouncement,
  useStartPermission,
  useStartRun,
} from "./runsHooks";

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

const emptyReport = {
  at: "",
  coverage: { complete: 0, seen_only: 0, incomplete: 0 },
  datasets: [],
  identify: {},
  expand: {},
  recompute: {},
  links: {},
  isolate: {},
  diff: { rows: 0, chunks: 0, fingerprint: "000000000000", retired_objects: 0, tally: [] },
  problems: [],
  other_sources: [],
  warnings: [],
};

const run = (no: number, stage: string, extra: Record<string, unknown> = {}) => ({
  id: `R-${String(no).padStart(6, "0")}`,
  kg: "main",
  source_id: "src_a",
  kind: "full",
  trigger: "manual",
  apply_mode: "auto",
  stage,
  started_at: "2030-01-02T03:04:05Z",
  updated_at: "2030-01-02T03:04:05Z",
  ended_at: null,
  end: null,
  accept: [],
  cancel_asked_at: null,
  report: emptyReport,
  ...extra,
});

const source = (lastStage: string | null) => ({
  id: "src_a",
  name: "A",
  adapter: "http",
  collector: "",
  disabled: false,
  datasets: [],
  last_run:
    lastStage === null
      ? null
      : {
          id: "R-000001",
          kg: "main",
          stage: lastStage,
          started_at: "2030-01-02T03:04:05Z",
          ended_at: null,
        },
});

const runsMeta = {
  trace_id: "tr",
  result_complete: { next_cursor: null, reason: null, returned: 1, truncated: false },
};

describe("[REQ-736] the sources are read again while a run of one is not over", () => {
  it("reads again every interval until every last run is over", async () => {
    let n = 0;
    const api = fakeApi({
      "GET /v1/sources": () => ({
        body: {
          data: [source(++n < 3 ? "computing" : "succeeded")],
          meta: { ...runsMeta, total: 1 },
        },
      }),
    });
    const hook = await renderHook(() => useSources());
    await wait(0);
    expect(api.asked).toHaveLength(1);
    expect(api.asked[0]?.search).toBe("?limit=1000");
    await wait(RUN_POLL_MS);
    expect(api.asked).toHaveLength(2);
    await wait(RUN_POLL_MS);
    expect(api.asked).toHaveLength(3);
    await wait(RUN_POLL_MS * 4);
    expect(api.asked).toHaveLength(3);
    expect(hook.result.current.state.status).toBe("ready");
    await hook.unmount();
    api.restore();
  });

  it("does not read again when no source has run yet", async () => {
    const api = fakeApi({ "GET /v1/sources": { body: { data: [source(null)], meta: runsMeta } } });
    const hook = await renderHook(() => useSources());
    await wait(RUN_POLL_MS * 3);
    expect(api.asked).toHaveLength(1);
    await hook.unmount();
    api.restore();
  });
});

describe("[REQ-736] the runs are listed by the filter of the view, a page at a time, and read again while one is open", () => {
  it("sends the filter, the size and the cursor, and stops reading when every run is over", async () => {
    let n = 0;
    const api = fakeApi({
      "GET /v1/sync-runs": () => ({
        body: { data: [run(5, ++n < 2 ? "applying" : "succeeded")], meta: runsMeta },
      }),
    });
    const hook = await renderHook(() =>
      useRunList({ source: "src_a", kg: "main", stage: "open" }, 25, "cur-1"),
    );
    await wait(0);
    expect(api.asked[0]?.search).toBe(
      "?limit=25&cursor=cur-1&filter[kg][equals]=main&filter[source_id][equals]=src_a&filter[stage][in]=receiving,computing,awaiting_confirmation,applying,volatile,settling",
    );
    const state = hook.result.current.state;
    expect(state.status === "ready" && state.data.runs.map((r) => r.id)).toEqual(["R-000005"]);
    expect(state.status === "ready" && state.data.page.next_cursor).toBeNull();
    await wait(RUN_POLL_MS);
    expect(api.asked).toHaveLength(2);
    await wait(RUN_POLL_MS * 4);
    expect(api.asked).toHaveLength(2);
    await hook.unmount();
    api.restore();
  });
});

describe("[REQ-736] one run is read until it is over, with what the caller may do", () => {
  it("gives the run and its allowed actions, then stops at an end", async () => {
    let n = 0;
    const api = fakeApi({
      "GET /v1/sync-runs/R-000007": () => {
        const over = ++n >= 3;
        return {
          body: {
            data: run(7, over ? "succeeded" : "receiving"),
            meta: {
              trace_id: "tr",
              allowed_actions: [{ action: "cancel", allowed: !over, reason_code: null }],
            },
          },
        };
      },
    });
    const hook = await renderHook(() => useRun("R-000007"));
    await wait(0);
    const first = hook.result.current.state;
    expect(first.status === "ready" && first.data.actions[0]?.allowed).toBe(true);
    await wait(RUN_POLL_MS * 2);
    expect(api.asked).toHaveLength(3);
    const last = hook.result.current.state;
    expect(last.status === "ready" && last.data.run.stage).toBe("succeeded");
    expect(last.status === "ready" && last.data.actions[0]?.allowed).toBe(false);
    await wait(RUN_POLL_MS * 5);
    expect(api.asked).toHaveLength(3);
    await hook.unmount();
    api.restore();
  });

  it("stops reading when a read fails and says why", async () => {
    let n = 0;
    const api = fakeApi({
      "GET /v1/sync-runs/R-000007": () =>
        ++n === 1
          ? { body: { data: run(7, "receiving"), meta: { trace_id: "tr", allowed_actions: [] } } }
          : problem(503, "server.feature_disabled"),
    });
    const hook = await renderHook(() => useRun("R-000007"));
    await wait(RUN_POLL_MS * 4);
    expect(api.asked).toHaveLength(2);
    const state = hook.result.current.state;
    expect(state.status === "error" && state.error.code).toBe("server.feature_disabled");
    await hook.unmount();
    api.restore();
  });
});

describe("[REQ-736] who may start a run comes from the roles of the token", () => {
  const tokenWith = (roles: string[]) => ({
    body: { data: { subject: { id: "u", kind: "person", display_name: "U", roles }, token: null } },
  });

  it("is unknown until the roles are read, and allowed for the operator role", async () => {
    const api = fakeApi({ "GET /v1/tokens/current": tokenWith(["viewer", "operator"]) });
    const states: string[] = [];
    const hook = await renderHook(() => {
      const permission = useStartPermission();
      states.push(permission);
      return permission;
    });
    await wait(0);
    expect(states[0]).toBe("unknown");
    expect(hook.result.current).toBe("allowed");
    await hook.unmount();
    api.restore();
  });

  it("is denied for any other role, for a token without a subject and for a failed read", async () => {
    for (const reply of [
      tokenWith(["viewer"]),
      { body: { data: { token: null } } },
      problem(401, "auth.token_invalid"),
    ]) {
      const api = fakeApi({ "GET /v1/tokens/current": reply });
      const hook = await renderHook(() => useStartPermission());
      await wait(0);
      expect(hook.result.current).toBe("denied");
      await hook.unmount();
      api.restore();
    }
  });
});

describe("[REQ-736] the start of a run", () => {
  const body = { kg: "main", source_id: "src_a", accept: ["first_apply" as const] };
  const started = { status: 202, body: { data: run(9, "receiving"), meta: { trace_id: "tr" } } };

  function starting(onStarted?: (id: string) => void) {
    let count = 0;
    return renderHook(() =>
      useStartRun({
        newKey: () => `start-key-${String(++count).padStart(4, "0")}`,
        onStarted: onStarted ? (r) => onStarted(r.id) : undefined,
      }),
    );
  }

  it("sends the body with a key, hands the run over, and uses a new key for the next start", async () => {
    const api = fakeApi({ "POST /v1/sync-runs": started });
    const seen: string[] = [];
    const hook = await starting((id) => seen.push(id));
    let ok: boolean | undefined;
    await act(async () => {
      ok = await hook.result.current.submit(body);
    });
    expect(ok).toBe(true);
    expect(seen).toEqual(["R-000009"]);
    expect(api.asked[0]?.body).toEqual(body);
    expect(api.asked[0]?.headers["idempotency-key"]).toBe("start-key-0001");
    expect(api.asked[0]?.authorization).toBe("Bearer tok");
    await act(async () => {
      await hook.result.current.submit(body);
    });
    expect(api.asked[1]?.headers["idempotency-key"]).toBe("start-key-0002");
    await hook.unmount();
    api.restore();
  });

  it("sends the same key again for the same attempt after a failure, and a new one when the body changes", async () => {
    let answer: unknown = problem(409, "conflict.ingest_run_open");
    const api = fakeApi({ "POST /v1/sync-runs": () => answer as never });
    const hook = await starting();
    await act(async () => {
      await hook.result.current.submit(body);
    });
    const failed = hook.result.current.state;
    expect(failed.status).toBe("error");
    answer = problem(503, "server.ingest_service_closed");
    await act(async () => {
      await hook.result.current.submit(body);
    });
    await act(async () => {
      await hook.result.current.submit({ ...body, accept: [] });
    });
    const keys = api.asked.map((a) => a.headers["idempotency-key"]);
    expect(keys).toEqual(["start-key-0001", "start-key-0001", "start-key-0002"]);
    await hook.unmount();
    api.restore();
  });

  it("tells the reads of the sources and the runs to read again", async () => {
    let listed = 0;
    const api = fakeApi({
      "GET /v1/sync-runs": () => {
        listed += 1;
        return { body: { data: [], meta: runsMeta } };
      },
      "POST /v1/sync-runs": started,
    });
    const hook = await renderHook(() => ({
      list: useRunList({ source: undefined, kg: undefined, stage: "all" }, 25, undefined),
      start: useStartRun({ newKey: () => "start-key-reread" }),
    }));
    await wait(0);
    expect(listed).toBe(1);
    await act(async () => {
      await hook.result.current.start.submit(body);
    });
    await wait(0);
    expect(listed).toBe(2);
    await hook.unmount();
    api.restore();
  });
});

describe("[REQ-736] the cancel of a run", () => {
  it("asks the run to cancel with a key, and keeps the same key when the ask is sent again after a failure", async () => {
    let answer: unknown = problem(503, "server.unavailable");
    const api = fakeApi({ "POST /v1/sync-runs/R-000007:cancel": () => answer as never });
    let count = 0;
    const hook = await renderHook(() =>
      useCancelRun({ newKey: () => `cancel-key-${++count}-xxxx` }),
    );
    await act(async () => {
      await hook.result.current.submit("R-000007");
    });
    expect(hook.result.current.state.status).toBe("error");
    answer = {
      status: 202,
      body: {
        data: run(7, "receiving", { cancel_asked_at: "2030-01-02T03:04:07Z" }),
        meta: { trace_id: "tr" },
      },
    };
    await act(async () => {
      await hook.result.current.submit("R-000007");
    });
    expect(hook.result.current.state.status).toBe("success");
    expect(api.asked.map((a) => a.headers["idempotency-key"])).toEqual([
      "cancel-key-1-xxxx",
      "cancel-key-1-xxxx",
    ]);
    expect(api.asked.map((a) => `${a.method} ${a.path}`)).toEqual([
      "POST /v1/sync-runs/R-000007:cancel",
      "POST /v1/sync-runs/R-000007:cancel",
    ]);
    await hook.unmount();
    api.restore();
  });
});

describe("[REQ-736] a change of the stage is said once, for the screen reader", () => {
  it("says nothing for the first stage, one sentence for each change, and starts over for another run", async () => {
    let id = "R-000007";
    let stage = "receiving";
    const hook = await renderHook(() => useStageAnnouncement(id, stage));
    expect(hook.result.current).toBe("");
    stage = "computing";
    await hook.rerender();
    expect(hook.result.current).toBe(
      "실행 R-000007의 단계가 바뀌었습니다. 이전: 소스에서 받는 중, 지금: 계산하는 중.",
    );
    await hook.rerender();
    expect(hook.result.current).toContain("계산하는 중");
    id = "R-000008";
    stage = "succeeded";
    await hook.rerender();
    expect(hook.result.current).toContain("실행 R-000007의");
    await hook.unmount();
  });

  it("says nothing while there is no run", async () => {
    const hook = await renderHook(() => useStageAnnouncement(undefined, undefined));
    expect(hook.result.current).toBe("");
    await hook.unmount();
  });
});
