// @vitest-environment happy-dom

import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { connection } from "./data";
import { RunScreen } from "./screens";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// ---- a small fake of the API and a way to draw and touch the run screen (screens may not import test-support) ----

interface Call {
  readonly method: string;
  readonly path: string;
  readonly search: string;
}
interface Reply {
  readonly status?: number;
  readonly body?: unknown;
  readonly problem?: boolean;
}
type Handler = Reply | ((call: Call) => Reply);

let calls: Call[] = [];

function stubApi(routes: Record<string, Handler>): void {
  calls = [];
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const [pathname = "", ...rest] = String(input).split("?");
    const method = init?.method ?? "GET";
    const call: Call = {
      method,
      path: pathname,
      search: rest.length === 0 ? "" : decodeURIComponent(`?${rest.join("?")}`),
    };
    calls.push(call);
    let reply = routes[`${method} ${pathname}`];
    if (typeof reply === "function") reply = reply(call);
    reply ??= problem(404, "not_found.resource", { resource: "route" });
    return new Response(JSON.stringify(reply.body), {
      status: reply.status ?? 200,
      headers: {
        "Content-Type": reply.problem ? "application/problem+json" : "application/json",
      },
    });
  });
}

const problem = (status: number, code: string, params: Record<string, unknown> = {}): Reply => ({
  status,
  problem: true,
  body: {
    type: `/v1/problems/${code}`,
    title: "Problem",
    detail: "Problem",
    code,
    fix: "Fix it.",
    status,
    trace_id: "tr-1",
    params,
  },
});

const meta = { trace_id: "tr-1" };

const who = (roles: string[]): Reply => ({
  body: {
    data: { subject: { id: "u1", kind: "person", display_name: "U", roles }, token: null },
    meta,
  },
});

const report = (patch: Record<string, unknown> = {}) => ({
  at: "2030-01-02T03:06:09Z",
  coverage: { complete: 1, seen_only: 0, incomplete: 0 },
  datasets: [],
  identify: {},
  expand: {},
  recompute: {},
  links: {},
  isolate: {},
  diff: { rows: 0, chunks: 0, fingerprint: "0123456789ab", retired_objects: 0, tally: [] },
  problems: [
    { code: "source_conflict", count: 3 },
    { code: "cell_error", count: 2 },
    { code: "cardinality", count: 0 },
  ],
  other_sources: [],
  warnings: [],
  ...patch,
});

const none = {
  type: null,
  closed: null,
  live: null,
  datasets: null,
  left_out: null,
  seen_only: null,
};

const run = (no: number, stage: string, patch: Record<string, unknown> = {}) => ({
  id: `R-${String(no).padStart(6, "0")}`,
  kg: "main",
  source_id: "src_a",
  kind: "full",
  trigger: "manual",
  apply_mode: "auto",
  stage,
  started_at: "2030-01-02T03:04:05Z",
  updated_at: "2030-01-02T03:04:06Z",
  ended_at: ["succeeded", "failed", "canceled", "discarded"].includes(stage)
    ? "2030-01-02T03:06:09Z"
    : null,
  end: null,
  accept: [],
  cancel_asked_at: null,
  guard: [],
  report: report(),
  ...patch,
});

const one = (r: unknown): Reply => ({
  body: {
    data: r,
    meta: { ...meta, allowed_actions: [{ action: "cancel", allowed: false, reason_code: null }] },
  },
});

const PROBLEMS = "GET /v1/kgs/main/sources/src_a/record-problems";

const line = (key: string, patch: Record<string, unknown> = {}) => ({
  kind: "source_conflict",
  dataset: "ds_servers",
  key,
  field: "name",
  reason: `attribute name of ${key} lost to another source`,
  ...patch,
});

const many = (from: number, count: number) =>
  Array.from({ length: count }, (_, i) => line(`SV-${String(from + i).padStart(4, "0")}`));

const page = (
  rows: unknown[],
  extra: { total?: number | null; next?: string | null; truncated?: boolean } = {},
): Reply => ({
  body: {
    data: rows,
    meta: {
      ...meta,
      result_complete: {
        total: extra.total === undefined ? null : extra.total,
        returned: rows.length,
        truncated: extra.truncated ?? false,
        reason: null,
        next_cursor: extra.next ?? null,
      },
    },
  },
});

const runList = (...ids: number[]): Reply => ({
  body: {
    data: ids.map((id) => run(id, "succeeded")),
    meta: {
      ...meta,
      result_complete: { next_cursor: null, reason: null, returned: ids.length, truncated: false },
    },
  },
});

/** The answers every test needs, then the ones the test adds or changes. */
function api(runReply: Reply, more: Record<string, Handler> = {}): void {
  stubApi({
    "GET /v1/tokens/current": who(["viewer"]),
    "GET /v1/sync-runs/R-000007": runReply,
    "GET /v1/sync-runs": runList(),
    [PROBLEMS]: page([], { total: 0 }),
    ...more,
  });
}

let root: Root | undefined;
let host: HTMLElement;

async function show(node: ReactElement, hash = "#/runs/R-000007"): Promise<void> {
  globalThis.location.hash = hash;
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => root?.render(node));
  await settle();
}

async function settle(times = 10): Promise<void> {
  for (let i = 0; i < times; i++) {
    await act(async () => {
      if (vi.isFakeTimers()) await vi.advanceTimersByTimeAsync(0);
      else await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

async function wait(ms: number): Promise<void> {
  for (let done = 0; done < ms; done += 50) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
  }
}

const text = (): string => host.textContent ?? "";
const button = (label: string): HTMLButtonElement | undefined =>
  [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const alerts = (): string =>
  [...host.querySelectorAll('[role="alert"]')].map((a) => a.textContent).join(" ");
const problemCalls = (): Call[] => calls.filter((c) => c.path.endsWith("/record-problems"));
const table = (): HTMLTableElement | null =>
  host.querySelector('table[aria-label="레코드 문제 목록"]');
const rows = (): string[] =>
  [...(table()?.querySelectorAll("tbody tr") ?? [])].map((tr) => tr.textContent ?? "");
const section = (title: string): HTMLElement | null =>
  [...host.querySelectorAll("section")].find(
    (s) => s.querySelector("h2")?.textContent === title,
  ) as HTMLElement | null;

async function click(element: Element | undefined): Promise<void> {
  if (!element) throw new Error("nothing to click");
  await act(async () => {
    element.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
  });
  await settle();
}

async function choose(label: string, value: string): Promise<void> {
  const field = [...host.querySelectorAll("label")].find((l) => l.textContent?.startsWith(label));
  const select = host.querySelector(`#${CSS.escape(field?.getAttribute("for") ?? "none")}`);
  if (!(select instanceof HTMLSelectElement)) throw new Error(`no select labelled ${label}`);
  await act(async () => {
    select.value = value;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  await settle();
}

beforeEach(() => {
  connection.setToken("tok");
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = undefined;
  host?.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
  vi.useRealTimers();
  connection.clear();
  globalThis.location.hash = "";
});

// ---- the list of the problems ----

describe("[REQ-779] the problems of the record of the source of a run", () => {
  it("lists them with kind, dataset, key, field and reason, and says how many there are", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: page([line("SV-0001"), line("SV-0002", { kind: "cell_error", field: "" })], {
        total: 2,
      }),
    });
    await show(<RunScreen id={"R-000007"} />);
    const heads = [...(table()?.querySelectorAll("thead th") ?? [])];
    expect(heads.slice(0, 5).map((th) => th.textContent)).toEqual([
      "종류",
      "데이터셋",
      "키",
      "필드",
      "이유",
    ]);
    expect(heads.every((th) => th.getAttribute("scope") === "col")).toBe(true);
    const lines = rows();
    expect(lines).toHaveLength(2);
    expect(lines[0]).toContain("소스 사이의 값 충돌");
    expect(lines[0]).toContain("ds_servers");
    expect(lines[0]).toContain("SV-0001");
    expect(lines[0]).toContain("attribute name of SV-0001 lost to another source");
    expect(lines[1]).toContain("셀 오류");
    expect(lines[1]).toContain("레코드 전체");
    expect(text()).toContain("문제는 전체 2건이고, 2건을 보입니다");
    expect(problemCalls().map((c) => c.search)).toEqual(["?limit=50"]);
  });

  it("says the list is what the KG holds now and not the record of the run", async () => {
    api(one(run(7, "succeeded")));
    await show(<RunScreen id={"R-000007"} />);
    const part = section("레코드 문제")?.textContent ?? "";
    expect(part).toContain("지금 KG에 남아 있는");
    expect(part).toContain("이 실행 때의 기록이 아닙니다");
    expect(part).toContain("다른 레코드의 문제는 이전 그대로");
  });

  it("says there are no problems in words and draws no table", async () => {
    api(one(run(7, "succeeded")));
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("문제가 없습니다");
    expect(table()).toBeNull();
  });

  it("shows the first lines with the whole count and adds the next page with 'more', no line twice", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: (call) =>
        call.search.includes("cursor=c1")
          ? page(many(50, 50), { next: null })
          : page(many(1, 50), { total: 99, next: "c1" }),
    });
    await show(<RunScreen id={"R-000007"} />);
    expect(rows()).toHaveLength(50);
    expect(text()).toContain("문제는 전체 99건이고, 50건을 보입니다");
    await click(button("더 보기"));
    expect(problemCalls().map((c) => c.search)).toEqual(["?limit=50", "?limit=50&cursor=c1"]);
    expect(rows()).toHaveLength(99);
    expect(rows().filter((r) => r.includes("SV-0050"))).toHaveLength(1);
    expect(text()).toContain("문제는 전체 99건이고, 99건을 보입니다");
    expect(button("더 보기")).toBeUndefined();
    const live = section("레코드 문제")?.querySelector("output.sr-only");
    expect(live?.textContent).toBe("49줄을 더 불러왔습니다. 지금 99줄을 보입니다.");
  });

  it("keeps the lines read and says so when the next page cannot be read, and tries again", async () => {
    let failing = true;
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: (call) => {
        if (!call.search.includes("cursor=c1")) return page(many(1, 3), { total: 6, next: "c1" });
        return failing ? problem(500, "server.internal") : page(many(4, 3));
      },
    });
    await show(<RunScreen id={"R-000007"} />);
    await click(button("더 보기"));
    expect(alerts()).toContain("더 읽지 못했습니다");
    expect(rows()).toHaveLength(3);
    failing = false;
    await click(button("더 보기"));
    expect(rows()).toHaveLength(6);
    expect(alerts()).not.toContain("더 읽지 못했습니다");
  });

  it("does not call the list whole when the server did not give all of it", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: page(many(1, 2), { total: 2, truncated: true }),
    });
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("서버가 이 목록을 끝까지 주지 않았습니다");
  });

  it("shows a kind it has no name for as the server gave it", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: page([line("SV-0001", { kind: "brand_new_kind" })], { total: 1 }),
    });
    await show(<RunScreen id={"R-000007"} />);
    expect(rows()[0]).toContain("brand_new_kind");
  });
});

describe("[REQ-779] the list is filtered by kind, and the filter is in the address", () => {
  const filtered = (call: Call): Reply =>
    call.search.includes("filter[kind][equals]=cell_error")
      ? page([line("SV-0009", { kind: "cell_error" })], { total: 2 })
      : page(many(1, 3), { total: 5, next: "c1" });

  it("offers the kinds the report counted, leaves out a kind with none, and asks for the one chosen", async () => {
    api(one(run(7, "succeeded")), { [PROBLEMS]: filtered });
    await show(<RunScreen id={"R-000007"} />);
    const select = [...host.querySelectorAll("select")].find((s) =>
      s.closest("div")?.textContent?.startsWith("종류로 필터링"),
    );
    const labels = [...(select?.querySelectorAll("option") ?? [])].map((o) => o.textContent);
    expect(labels).toEqual(["모든 종류", "소스 사이의 값 충돌 (3건)", "셀 오류 (2건)"]);
    await choose("종류로 필터링", "cell_error");
    expect(globalThis.location.hash).toBe("#/runs/R-000007?problem_kind=cell_error");
    expect(problemCalls().at(-1)?.search).toBe("?limit=50&filter[kind][equals]=cell_error");
    expect(rows()).toHaveLength(1);
    expect(text()).toContain("‘셀 오류’ 문제는 전체 2건이고, 1건을 보입니다");
  });

  it("reads the filter from the address, so a new load or a shared link shows the same list", async () => {
    api(one(run(7, "succeeded")), { [PROBLEMS]: filtered });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007?problem_kind=cell_error");
    expect(problemCalls().map((c) => c.search)).toEqual([
      "?limit=50&filter[kind][equals]=cell_error",
    ]);
    const select = host.querySelector("select");
    expect(select?.value).toBe("cell_error");
  });

  it("starts the list over from the first page when the filter changes, with no cursor of the old list", async () => {
    api(one(run(7, "succeeded")), { [PROBLEMS]: filtered });
    await show(<RunScreen id={"R-000007"} />);
    await click(button("더 보기"));
    expect(problemCalls().at(-1)?.search).toBe("?limit=50&cursor=c1");
    await choose("종류로 필터링", "cell_error");
    expect(problemCalls().at(-1)?.search).not.toContain("cursor");
    expect(rows()).toHaveLength(1);
    await click(button("필터링 지우기"));
    expect(globalThis.location.hash).toBe("#/runs/R-000007");
    expect(problemCalls().at(-1)?.search).toBe("?limit=50");
    expect(rows()).toHaveLength(3);
  });

  it("says no problem of the kind and offers to clear the filter", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: (call) =>
        call.search.includes("filter") ? page([], { total: 0 }) : page(many(1, 2), { total: 2 }),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007?problem_kind=cell_error");
    expect(text()).toContain("이 종류의 문제가 없습니다");
    await click(button("필터링 지우기"));
    expect(rows()).toHaveLength(2);
  });

  it("keeps the kind of the address in the list when the report did not count it, and mends a kind the server refuses", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: (call) =>
        call.search.includes("filter")
          ? problem(400, "invalid_input.param_invalid", { param: "filter" })
          : page(many(1, 2), { total: 2 }),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007?problem_kind=no_such_kind");
    expect(alerts()).toContain("이 종류의 문제를 찾을 수 없습니다");
    expect(alerts()).toContain("‘no_such_kind’");
    expect(host.querySelector("select")?.value).toBe("no_such_kind");
    await click(button("필터링 지우기"));
    expect(rows()).toHaveLength(2);
    expect(globalThis.location.hash).toBe("#/runs/R-000007");
  });
});

describe("[REQ-779] what the list says when it cannot be shown, and the rest of the run stays", () => {
  it("says the role the list needs when the caller may read the run but not the KG", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: problem(403, "permission.role_missing", { required: ["read"] }),
    });
    await show(<RunScreen id={"R-000007"} />);
    const part = section("레코드 문제")?.textContent ?? "";
    expect(part).toContain("문제 목록을 볼 권한이 없습니다");
    expect(part).toContain("read 역할이 있어야 합니다");
    expect(table()).toBeNull();
    expect(text()).toContain("실행 보고서");
    expect(text()).toContain("성공했습니다");
  });

  it("says a server without the route does not give the list, for a 404 and for a 503", async () => {
    for (const reply of [
      problem(404, "not_found.resource", { resource: "route" }),
      problem(503, "server.feature_disabled"),
    ]) {
      api(one(run(7, "succeeded")), { [PROBLEMS]: reply });
      await show(<RunScreen id={"R-000007"} />);
      expect(section("레코드 문제")?.textContent).toContain("이 서버는 문제 목록을 주지 않습니다");
      expect(text()).toContain("실행 보고서");
      expect(host.querySelector('[role="alert"]')).toBeNull();
      await act(async () => root?.unmount());
      host.remove();
      vi.unstubAllGlobals();
    }
  });

  it("says a read that failed inside the section only, and reads again on 'try again'", async () => {
    let n = 0;
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: () =>
        ++n === 1 ? problem(500, "server.internal") : page(many(1, 2), { total: 2 }),
    });
    await show(<RunScreen id={"R-000007"} />);
    const failed = section("레코드 문제");
    expect(failed?.querySelector('[role="alert"]')).not.toBeNull();
    expect(text()).toContain("실행 보고서");
    expect(text()).toContain("진행 상황");
    await click(button("다시 시도"));
    expect(rows()).toHaveLength(2);
    expect(problemCalls()).toHaveLength(2);
  });

  it("says the KG is gone, by its name", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: problem(404, "not_found.resource", { resource: "kg" }),
    });
    await show(<RunScreen id={"R-000007"} />);
    expect(section("레코드 문제")?.textContent).toContain("‘main’라는 KG가 없거나");
    expect(text()).toContain("실행 보고서");
  });

  it("does not ask for the list of a run that names no KG, and says why", async () => {
    api(one(run(7, "succeeded", { kg: "" })));
    await show(<RunScreen id={"R-000007"} />);
    expect(section("레코드 문제")?.textContent).toContain("KG가 적혀 있지 않아");
    expect(problemCalls()).toHaveLength(0);
    expect(calls.filter((c) => c.path === "/v1/sync-runs")).toHaveLength(0);
  });
});

describe("[REQ-779] a run that is not over, and a source that has a newer run", () => {
  it("reads the list when the screen opens and once more when the run is over, never every few seconds", async () => {
    vi.useFakeTimers();
    let n = 0;
    api(one(run(7, "receiving")), {
      "GET /v1/sync-runs/R-000007": () => one(run(7, ++n < 3 ? "receiving" : "succeeded")),
      [PROBLEMS]: () => page(many(1, 2), { total: 2 }),
    });
    await show(<RunScreen id={"R-000007"} />);
    await wait(0);
    expect(problemCalls()).toHaveLength(1);
    expect(text()).toContain("이 실행은 아직 끝나지 않았습니다");
    await wait(3000);
    expect(problemCalls()).toHaveLength(1);
    await wait(3000);
    expect(text()).toContain("성공했습니다");
    expect(problemCalls()).toHaveLength(2);
    expect(text()).not.toContain("이 실행은 아직 끝나지 않았습니다");
    await wait(30000);
    expect(problemCalls()).toHaveLength(2);
    expect(rows()).toHaveLength(2);
  });

  it("says a newer run of the source may have changed the list, and links to it", async () => {
    api(one(run(7, "succeeded")), { "GET /v1/sync-runs": runList(12) });
    await show(<RunScreen id={"R-000007"} />);
    const asked = calls.find((c) => c.path === "/v1/sync-runs");
    expect(asked?.search).toBe("?limit=1&filter[kg][equals]=main&filter[source_id][equals]=src_a");
    expect(text()).toContain("더 새 실행(실행 R-000012)이 있어서");
    expect(text()).toContain("이 실행 뒤에 바뀌었을 수 있습니다");
    const link = [...host.querySelectorAll("a")].find(
      (a) => a.getAttribute("href") === "#/runs/R-000012",
    );
    expect(link?.textContent).toBe("실행 R-000012");
  });

  it("says nothing of a newer run when this one is the newest, or when it cannot be known", async () => {
    for (const reply of [runList(7), problem(500, "server.internal")]) {
      api(one(run(7, "succeeded")), { "GET /v1/sync-runs": reply });
      await show(<RunScreen id={"R-000007"} />);
      expect(text()).not.toContain("더 새 실행");
      await act(async () => root?.unmount());
      host.remove();
      vi.unstubAllGlobals();
    }
  });
});

describe("[REQ-779] a long key, a long reason and a control character are drawn as text", () => {
  const long = `K-${"x".repeat(300)}`;

  it("folds a long text, opens a line with a button that says which line and whether it is open", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: page([line(long), line("SV-0002")], { total: 2 }),
    });
    await show(<RunScreen id={"R-000007"} />);
    expect(rows()[0]).not.toContain(long);
    expect(rows()[0]).toContain("…");
    const open = button("펼치기");
    expect(open?.getAttribute("aria-label")).toBe("1번째 줄 펼치기");
    expect(open?.getAttribute("aria-expanded")).toBe("false");
    expect(rows()[1]).not.toContain("펼치기");
    await click(open);
    expect(rows()[0]).toContain(long);
    const close = button("접기");
    expect(close?.getAttribute("aria-label")).toBe("1번째 줄 접기");
    expect(close?.getAttribute("aria-expanded")).toBe("true");
    await click(close);
    expect(rows()[0]).not.toContain(long);
  });

  it("draws markup as text and writes a line break and a mark that turns text around as escapes", async () => {
    const markup = '<img src=x onerror="alert(1)"> and <b>bold</b>';
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: page(
        [line("SV-0001", { reason: markup }), line("SV-\n0002", { reason: "end‮" })],
        { total: 2 },
      ),
    });
    await show(<RunScreen id={"R-000007"} />);
    expect(table()?.querySelector("img")).toBeNull();
    expect(table()?.querySelector("b")).toBeNull();
    expect(rows()[0]).toContain(markup);
    expect(rows()[1]).toContain("SV-\\n0002");
    expect(rows()[1]).toContain("end\\u202e");
    expect(rows()[1]).not.toContain("‮");
  });

  it("does not let a wide text push the page wider: the long cells break anywhere", async () => {
    api(one(run(7, "succeeded")), {
      [PROBLEMS]: page([line(long, { reason: "r".repeat(400) })], { total: 1 }),
    });
    await show(<RunScreen id={"R-000007"} />);
    const cells = [...(table()?.querySelectorAll("tbody td") ?? [])];
    expect(cells[2]?.querySelector("code")?.className).toContain("break-all");
    expect(cells[4]?.querySelector("span")?.className).toContain("wrap-anywhere");
  });
});

// ---- the reasons of the safeguards ----

describe("[REQ-779] the reasons the safeguards found, and whether they stopped the run", () => {
  const stopped = (guard: unknown[]) =>
    run(7, "canceled", {
      end: { class: "product", code: "ingest_guard_stop", reason: null },
      guard,
    });

  it("tells each reason that stopped the run with what it found, its numbers and how to accept it", async () => {
    api(
      one(
        stopped([
          { code: "first_apply", stop: true, ...none },
          { code: "mass_loss", stop: true, ...none, type: "Server", closed: 12, live: 40 },
          { code: "incomplete", stop: true, ...none, datasets: 5, left_out: 2, seen_only: 1 },
        ]),
      ),
    );
    await show(<RunScreen id={"R-000007"} />);
    const part = section("안전장치");
    const items = [...(part?.querySelectorAll("li") ?? [])].map((li) => li.textContent ?? "");
    expect(items).toHaveLength(3);
    expect(items[0]).toContain("처음 적용");
    expect(items[0]).toContain("멈춤");
    expect(items[0]).toContain("이 이유로 실행이 멈췄습니다");
    expect(items[0]).toContain("accept: first_apply");
    expect(items[1]).toContain("객체가 많이 사라짐");
    expect(items[1]).toContain("Server");
    expect(items[1]).toContain("12개");
    expect(items[1]).toContain("40개");
    expect(items[2]).toContain("읽지 못했거나 받지 못한 데이터셋2개");
    expect(part?.querySelector('a[href="#/runs"]')?.textContent).toBe("수집 실행");
    expect(text()).toContain("멈춘 이유는 아래 '안전장치' 구역에 있습니다");
  });

  it("tells a reason that did not stop the run in a line, and whether the run accepted it", async () => {
    api(
      one(
        run(7, "succeeded", {
          accept: ["definitions_changed"],
          guard: [
            { code: "computation_rules_changed", stop: false, ...none },
            { code: "definitions_changed", stop: false, ...none },
          ],
        }),
      ),
    );
    await show(<RunScreen id={"R-000007"} />);
    const items = [...(section("안전장치")?.querySelectorAll("li") ?? [])].map(
      (li) => li.textContent ?? "",
    );
    expect(items[0]).toContain("멈추지 않음");
    expect(items[0]).toContain(
      "멈추지 않았습니다. 계산 규칙이 바뀌어서 KG 전체를 다시 계산했습니다.",
    );
    expect(items[0]).toContain("받아들이지 않아도 됐습니다");
    expect(items[1]).toContain("이 실행은 이 이유를 받아들이고 시작했습니다");
    expect(section("안전장치")?.querySelector("a")).toBeNull();
  });

  it("says when there is no reason, for a run that is over and for one that is not judged yet", async () => {
    api(one(run(7, "succeeded")));
    await show(<RunScreen id={"R-000007"} />);
    expect(section("안전장치")?.textContent).toContain("안전장치가 찾은 이유가 없습니다.");
    await act(async () => root?.unmount());
    host.remove();
    api(one(run(7, "receiving")));
    await show(<RunScreen id={"R-000007"} />);
    expect(section("안전장치")?.textContent).toContain("아직 찾은 이유가 없습니다");
  });

  it("says a stop the server gave no reason for, and draws a run an older server answered with no guard", async () => {
    api(one(stopped([])));
    await show(<RunScreen id={"R-000007"} />);
    expect(section("안전장치")?.textContent).toContain("이유를 주지 않았습니다");
    await act(async () => root?.unmount());
    host.remove();
    const { guard: _guard, ...older } = run(7, "succeeded");
    api(one(older));
    await show(<RunScreen id={"R-000007"} />);
    expect(section("안전장치")?.textContent).toContain("안전장치가 찾은 이유가 없습니다.");
    expect(text()).toContain("실행 보고서");
  });

  it("shows a reason it does not know by its code", async () => {
    api(one(run(7, "failed", { guard: [{ code: "disk_full", stop: true, ...none }] })));
    await show(<RunScreen id={"R-000007"} />);
    const item = section("안전장치")?.querySelector("li")?.textContent ?? "";
    expect(item).toContain("disk_full");
    expect(item).toContain("이 화면이 모르는 이유입니다");
  });
});
