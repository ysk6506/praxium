// @vitest-environment happy-dom

import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { connection } from "./data";
import { RunScreen, RunsScreen } from "./screens";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// ---- a small fake of the API and a way to draw and touch the screens (screens may not import test-support) ----

interface Call {
  readonly method: string;
  readonly path: string;
  readonly search: string;
  readonly body: unknown;
  readonly headers: Readonly<Record<string, string>>;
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
    // The client asks for a path with its query, as written ("/v1/sync-runs?limit=25").
    const [pathname = "", ...rest] = String(input).split("?");
    const search = rest.length === 0 ? "" : `?${rest.join("?")}`;
    const method = init?.method ?? "GET";
    const headers = new Headers(init?.headers);
    const call: Call = {
      method,
      path: pathname,
      search: decodeURIComponent(search),
      body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
      headers: Object.fromEntries([...headers.entries()].map(([k, v]) => [k.toLowerCase(), v])),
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
const listMeta = (next: string | null = null) => ({
  ...meta,
  result_complete: { next_cursor: next, reason: null, returned: 1, truncated: next !== null },
});

const who = (roles: string[]): Reply => ({
  body: {
    data: { subject: { id: "u1", kind: "person", display_name: "U", roles }, token: null },
    meta,
  },
});

const source = (patch: Record<string, unknown> = {}) => ({
  id: "src_a",
  name: "서버 목록",
  adapter: "http",
  collector: "",
  disabled: false,
  datasets: [{ id: "ds_1", kind: "table", name: "서버", receive_mode: "full" }],
  last_run: {
    id: "R-000003",
    kg: "main",
    stage: "succeeded",
    started_at: "2030-01-02T03:04:05Z",
    ended_at: "2030-01-02T03:06:09Z",
  },
  ...patch,
});

const report = (patch: Record<string, unknown> = {}) => ({
  at: "2030-01-02T03:06:09Z",
  coverage: { complete: 1, seen_only: 0, incomplete: 0 },
  datasets: [
    {
      dataset: "ds_servers",
      pages: 1,
      records: 120,
      unreadable: 0,
      skipped: 0,
      coverage: "complete",
      added: 120,
      modified: 0,
      unchanged: 0,
      deleted: 0,
      unseen: 0,
      returned: 0,
      duplicates: 0,
      released: 0,
    },
  ],
  identify: { new_objects: 120 },
  expand: {},
  recompute: { objects: 120 },
  links: {},
  isolate: {},
  diff: {
    rows: 120,
    chunks: 1,
    fingerprint: "0123456789ab",
    retired_objects: 0,
    tally: [{ kind: "object", type: "Server", change: "added", rows: 120 }],
  },
  problems: [],
  other_sources: [],
  warnings: [{ code: "identify_left", count: 2 }],
  ...patch,
});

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
  ended_at: null,
  end: null,
  accept: [],
  cancel_asked_at: null,
  review: { round: 0, changed: false },
  report: report(),
  ...patch,
});

const one = (r: unknown, cancel: boolean, review = false): Reply => ({
  body: {
    data: r,
    meta: {
      ...meta,
      allowed_actions: [
        { action: "cancel", allowed: cancel, reason_code: null },
        { action: "confirm", allowed: review, reason_code: null },
        { action: "discard", allowed: review, reason_code: null },
      ],
    },
  },
});

const sources = (...list: unknown[]): Reply => ({ body: { data: list, meta: listMeta() } });
const runs = (list: unknown[], next: string | null = null): Reply => ({
  body: { data: list, meta: listMeta(next) },
});

/** The answers every screen test needs, then the ones the test adds or changes. */
function api(roles: string[], more: Record<string, Handler> = {}): void {
  stubApi({
    "GET /v1/tokens/current": who(roles),
    "GET /v1/kgs": { body: { data: [], meta: listMeta() } },
    "GET /v1/sources": sources(source()),
    "GET /v1/sync-runs": runs([run(3, "succeeded", { ended_at: "2030-01-02T03:06:09Z" })]),
    ...more,
  });
}

let root: Root | undefined;
let host: HTMLElement;

async function show(node: ReactElement, hash = "#/runs"): Promise<void> {
  globalThis.location.hash = hash;
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => root?.render(node));
  await settle();
}

async function settle(times = 8): Promise<void> {
  for (let i = 0; i < times; i++) {
    await act(async () => {
      if (vi.isFakeTimers()) await vi.advanceTimersByTimeAsync(0);
      else await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

/** Let `ms` of fake time pass, a step at a time, with the answers of the fake API settling between the steps. */
async function wait(ms: number): Promise<void> {
  for (let done = 0; done < ms; done += 50) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(50);
    });
  }
}

const text = (): string => host.textContent ?? "";
const buttons = (root: ParentNode = host): HTMLButtonElement[] => [
  ...root.querySelectorAll("button"),
];
const button = (label: string, within: ParentNode = host): HTMLButtonElement | undefined =>
  buttons(within).find((b) => b.textContent?.trim() === label);
const dialog = (): HTMLElement | null => document.querySelector('[role="alertdialog"]');
const alerts = (): string =>
  [...host.querySelectorAll('[role="alert"]')].map((a) => a.textContent).join(" ");

async function click(element: Element | undefined): Promise<void> {
  if (!element) throw new Error("nothing to click");
  await act(async () => {
    element.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
  });
}

async function choose(label: string, value: string): Promise<void> {
  const field = [...host.querySelectorAll("label")].find((l) => l.textContent?.startsWith(label));
  const select = host.querySelector(`#${CSS.escape(field?.getAttribute("for") ?? "none")}`);
  if (!(select instanceof HTMLSelectElement)) throw new Error(`no select labelled ${label}`);
  await act(async () => {
    select.value = value;
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

async function check(label: string): Promise<void> {
  const box = [...host.querySelectorAll('[role="checkbox"]')].find((b) =>
    b.closest("div")?.textContent?.startsWith(label),
  );
  await click(box);
}

async function submit(): Promise<void> {
  await act(async () => {
    host
      .querySelector("form")
      ?.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  });
  await settle();
}

const counter = (prefix: string) => {
  let n = 0;
  return () => `${prefix}-${String(++n).padStart(4, "0")}`;
};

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

// ---- the screen of the sources and the runs ----

describe("[REQ-736] the sources and the form to start a run", () => {
  it("lists each source with its name, adapter, dataset count, switch and last run", async () => {
    api(["viewer", "operator"], {
      "GET /v1/sources": sources(
        source(),
        source({ id: "src_b", name: "꺼 둔 소스", disabled: true, last_run: null, datasets: [] }),
      ),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    const table = host.querySelector('table[aria-label="소스 목록"]') as HTMLElement;
    const rows = [...table.querySelectorAll("tbody tr")].map((tr) => tr.textContent ?? "");
    expect(rows[0]).toContain("src_a");
    expect(rows[0]).toContain("서버 목록");
    expect(rows[0]).toContain("http");
    expect(rows[0]).toContain("켜짐");
    expect(rows[0]).toContain("실행 R-000003");
    expect(rows[0]).toContain("성공");
    expect(rows[0]).toContain("2030-01-02 03:04:05 UTC");
    expect(rows[1]).toContain("꺼짐");
    expect(rows[1]).toContain("실행한 적 없음");
    expect(table.querySelector('a[href="#/runs/R-000003"]')).not.toBeNull();
  });

  it("shows no way to start for a caller without the operator role, and says which role is needed", async () => {
    api(["viewer"]);
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(host.querySelector("form")).toBeNull();
    expect(button("실행 시작")).toBeUndefined();
    expect(text()).toContain("operator 역할이 있어야 합니다");
    // The lists are still there to read.
    expect(host.querySelector('table[aria-label="소스 목록"]')).not.toBeNull();
  });

  it("starts a run with the KG, the source and the reasons chosen, a key, and opens the run", async () => {
    const opened: string[] = [];
    api(["operator"], {
      "POST /v1/sync-runs": { status: 202, body: { data: run(9, "receiving"), meta } },
    });
    await show(<RunsScreen onOpenRun={(id) => opened.push(id)} newKey={counter("start-key")} />);
    await choose("소스", "src_a");
    await check("처음 적용");
    await check("정의가 바뀜");
    await submit();
    const post = calls.find((c) => c.method === "POST");
    expect(post?.path).toBe("/v1/sync-runs");
    expect(post?.body).toEqual({
      kg: "main",
      source_id: "src_a",
      accept: ["first_apply", "definitions_changed"],
    });
    expect(post?.headers["idempotency-key"]).toBe("start-key-0001");
    expect(opened).toEqual(["R-000009"]);
  });

  it("tells a form that is not filled in, in words, and sends nothing", async () => {
    api(["operator"], { "GET /v1/sources": sources(source(), source({ id: "src_b" })) });
    await show(<RunsScreen onOpenRun={() => {}} />);
    await submit();
    expect(calls.some((c) => c.method === "POST")).toBe(false);
    expect(alerts()).toContain("실행할 소스를 고르십시오");
    const select = host.querySelector("select");
    expect(select?.getAttribute("aria-invalid")).toBe("true");
    expect(document.activeElement).toBe(select);
  });

  it("has the source chosen when there is only one, and not when there are several", async () => {
    api(["operator"]);
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(host.querySelector<HTMLSelectElement>("form select")?.value).toBe("src_a");
    await act(async () => root?.unmount());
    host.remove();
    api(["operator"], { "GET /v1/sources": sources(source(), source({ id: "src_b" })) });
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(host.querySelector<HTMLSelectElement>("form select")?.value).toBe("");
  });

  it("does not start a source that is turned off", async () => {
    api(["operator"], { "GET /v1/sources": sources(source({ disabled: true })) });
    await show(<RunsScreen onOpenRun={() => {}} />);
    // It is in the list, with the reason, and cannot be picked; nothing is chosen for the person.
    const option = [...host.querySelectorAll("form option")].find((o) =>
      o.textContent?.includes("꺼짐"),
    );
    expect((option as HTMLOptionElement).disabled).toBe(true);
    expect(host.querySelector<HTMLSelectElement>("form select")?.value).toBe("");
    // A value that gets in anyway is still refused before anything is sent.
    await choose("소스", "src_a");
    await submit();
    expect(calls.some((c) => c.method === "POST")).toBe(false);
    expect(alerts()).toContain("꺼진 소스");
  });

  it("keeps a source of files out of the choice, says once where to collect it, and does not start it", async () => {
    api(["operator"], {
      "GET /v1/sources": sources(
        source(),
        source({ id: "src_files", name: "파일 목록", adapter: "file" }),
        source({ id: "src_more_files", name: "파일 둘", adapter: "file" }),
      ),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    const options = [...host.querySelectorAll<HTMLOptionElement>("form option")];
    const file = options.filter((o) => o.textContent?.includes("파일 소스"));
    expect(file.map((o) => o.value)).toEqual(["src_files", "src_more_files"]);
    expect(file.every((o) => o.disabled)).toBe(true);
    expect(options.find((o) => o.value === "src_a")?.disabled).toBe(false);
    // The one source that can be started is chosen; the sentence about files is there once, not once per file.
    expect(host.querySelector<HTMLSelectElement>("form select")?.value).toBe("src_a");
    const form = host.querySelector("form")?.textContent ?? "";
    expect(form.split("파일 소스는 명령줄의 praxium ingest run으로 수집합니다")).toHaveLength(2);
    // A file source that gets in anyway is refused before anything is sent, with the same words.
    await choose("소스", "src_files");
    await submit();
    expect(calls.some((c) => c.method === "POST")).toBe(false);
    expect(alerts()).toContain("파일 소스는 서버에서 실행하지 않습니다");
  });

  it("says nothing about files when no source reads them", async () => {
    api(["operator"]);
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(text()).not.toContain("praxium ingest run");
    expect(text()).not.toContain("파일 소스");
  });

  it("tells a start of a file source that the server refused as the command line's work", async () => {
    api(["operator"], {
      "POST /v1/sync-runs": problem(409, "conflict.ingest_config_error", {
        code: "ingest_source_not_on_server",
      }),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    await submit();
    expect(alerts()).toContain("파일 소스는 서버에서 실행하지 않습니다");
    expect(alerts()).toContain("praxium ingest run");
  });

  it("says a source that never ran needs the first apply, and stops saying it once chosen", async () => {
    api(["operator"], {
      "GET /v1/sources": sources(source({ last_run: null }), source({ id: "src_b" })),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(text()).not.toContain("아직 실행한 적이 없습니다");
    await choose("소스", "src_b");
    expect(text()).not.toContain("아직 실행한 적이 없습니다");
    await choose("소스", "src_a");
    expect(text()).toContain("아직 실행한 적이 없습니다");
    expect(text()).toContain("처음 적용");
    await check("처음 적용");
    expect(text()).not.toContain("아직 실행한 적이 없습니다");
  });

  it("explains each reason in easy words next to its box", async () => {
    api(["operator"]);
    await show(<RunsScreen onOpenRun={() => {}} />);
    const boxes = [...host.querySelectorAll('[role="checkbox"]')];
    expect(boxes).toHaveLength(5);
    for (const box of boxes) {
      const help = host.querySelector(
        `#${CSS.escape(box.getAttribute("aria-describedby") ?? "none")}`,
      );
      expect(help?.textContent?.length ?? 0).toBeGreaterThan(10);
    }
  });

  it("links to the run that is open when the server says the source already has one", async () => {
    api(["operator"], {
      "POST /v1/sync-runs": problem(409, "conflict.ingest_run_open", { run_id: "R-000012" }),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    await choose("소스", "src_a");
    await submit();
    expect(alerts()).toContain("이미 실행 중");
    expect(host.querySelector('[role="alert"] a')?.getAttribute("href")).toBe("#/runs/R-000012");
  });

  it("says in words that the server does not ingest, when the start is refused with 503", async () => {
    api(["operator"], {
      "POST /v1/sync-runs": problem(503, "server.feature_disabled", {
        feature: "source_ingestion",
        flag: "-source-ingestion",
      }),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    await choose("소스", "src_a");
    await submit();
    expect(alerts()).toContain("-source-ingestion 없이 시작되어 수집을 하지 않습니다");
  });

  it("says in words that the server does not ingest, when the lists cannot be read", async () => {
    api(["operator"], {
      "GET /v1/sources": problem(503, "server.feature_disabled", {
        feature: "source_ingestion",
        flag: "-source-ingestion",
      }),
      "GET /v1/sync-runs": problem(503, "server.feature_disabled", {
        feature: "source_ingestion",
        flag: "-source-ingestion",
      }),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(alerts()).toContain("수집을 하지 않습니다");
    expect(host.querySelector("form")).toBeNull();
    // Said once: the list of runs is left out, since it would only say it again.
    expect(host.querySelectorAll('[role="alert"]').length).toBe(1);
    expect(host.querySelector('table[aria-label="실행 목록"]')).toBeNull();
  });

  it("says another failure of the sources and still lists the runs", async () => {
    api(["operator"], { "GET /v1/sources": problem(503, "server.unavailable") });
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(alerts()).toContain("서버가");
    expect(host.querySelector('table[aria-label="실행 목록"]')).not.toBeNull();
  });

  it("shows the trace id for a definition or setting that stops the start", async () => {
    api(["operator"], {
      "POST /v1/sync-runs": problem(409, "conflict.ingest_config_error", {
        code: "org_property_rejected",
      }),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    await choose("소스", "src_a");
    await submit();
    expect(alerts()).toContain("정의나 설정 때문에 시작할 수 없습니다");
    expect(alerts()).toContain("org_property_rejected");
    expect(alerts()).toContain("tr-1");
  });

  it("says the operator role is needed when the server refuses the start with 403", async () => {
    api(["operator"], { "POST /v1/sync-runs": problem(403, "permission.role_missing") });
    await show(<RunsScreen onOpenRun={() => {}} />);
    await choose("소스", "src_a");
    await submit();
    expect(alerts()).toContain("operator 역할이 있어야 합니다");
  });

  it("sends the same key again when the same start is sent again after a failure", async () => {
    let answers = 0;
    api(["operator"], {
      "POST /v1/sync-runs": () =>
        ++answers === 1
          ? problem(503, "server.ingest_service_closed")
          : { status: 202, body: { data: run(9, "receiving"), meta } },
    });
    await show(<RunsScreen onOpenRun={() => {}} newKey={counter("retry-key")} />);
    await choose("소스", "src_a");
    await submit();
    expect(alerts()).toContain("내려가는 중");
    await submit();
    const keys = calls.filter((c) => c.method === "POST").map((c) => c.headers["idempotency-key"]);
    expect(keys).toEqual(["retry-key-0001", "retry-key-0001"]);
  });

  it("says there is nothing to start when there are no sources", async () => {
    api(["operator"], { "GET /v1/sources": sources() });
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(text()).toContain("소스가 없습니다");
    expect(host.querySelector("form")).toBeNull();
  });
});

describe("[REQ-736] the list of runs", () => {
  it("lists the runs, newest first as the server gave them, with stage, start and time taken", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs": runs([
        run(4, "computing"),
        run(3, "failed", {
          ended_at: "2030-01-02T03:06:09Z",
          end: { class: "config", code: "x", reason: null },
        }),
      ]),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    const rows = [...host.querySelectorAll('table[aria-label="실행 목록"] tbody tr')].map(
      (tr) => tr.textContent ?? "",
    );
    expect(rows[0]).toContain("실행 R-000004");
    expect(rows[0]).toContain("계산하는 중");
    expect(rows[1]).toContain("실행 R-000003");
    expect(rows[1]).toContain("실패");
    expect(rows[1]).toContain("2분 4초");
    expect(calls.find((c) => c.path === "/v1/sync-runs")?.search).toBe("?limit=25");
  });

  it("says there are no runs yet, and what to do about it", async () => {
    api(["operator"], { "GET /v1/sync-runs": runs([]) });
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(text()).toContain("아직 실행이 없습니다");
    expect(text()).toContain("위에서 소스를 골라");
  });

  it("reads the filter from the address, asks the server for it, and can clear it", async () => {
    api(["operator"], { "GET /v1/sync-runs": runs([]) });
    await show(<RunsScreen onOpenRun={() => {}} />, "#/runs?source=src_a&kg=main&stage=failed");
    const asked = calls.find((c) => c.path === "/v1/sync-runs")?.search;
    expect(asked).toBe(
      "?limit=25&filter[kg][equals]=main&filter[source_id][equals]=src_a&filter[stage][equals]=failed",
    );
    expect(text()).toContain("조건에 맞는 실행이 없습니다");
    await click(button("필터링 지우기", host.querySelector("main") ?? host));
    expect(globalThis.location.hash).toBe("#/runs");
  });

  it("puts a chosen stage in the address and asks again for the open ones", async () => {
    api(["operator"]);
    await show(<RunsScreen onOpenRun={() => {}} />);
    await choose("단계로 필터링", "open");
    expect(globalThis.location.hash).toBe("#/runs?stage=open");
    await settle();
    const last = calls.filter((c) => c.path === "/v1/sync-runs").at(-1);
    expect(last?.search).toContain(
      "filter[stage][in]=receiving,computing,awaiting_confirmation,applying,volatile,settling",
    );
  });

  it("goes to the next page with the cursor the server gave", async () => {
    api(["operator"], {
      "GET /v1/sync-runs": (call) =>
        call.search.includes("cursor=c2")
          ? runs([run(1, "succeeded")])
          : runs([run(2, "succeeded")], "c2"),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    expect(text()).toContain("실행 R-000002");
    await click(button("다음"));
    await settle();
    expect(calls.filter((c) => c.path === "/v1/sync-runs").at(-1)?.search).toBe(
      "?limit=25&cursor=c2",
    );
    expect(text()).toContain("실행 R-000001");
    expect(text()).not.toContain("실행 R-000002 ");
  });
});

// ---- the screen of one run ----

describe("[REQ-736] one run", () => {
  it("shows the stage, the times, how it ended and what to do next", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs/R-000007": one(
        run(7, "failed", {
          ended_at: "2030-01-02T03:06:09Z",
          end: { class: "transient", code: "source_unreachable", reason: "connect refused" },
          accept: ["first_apply"],
        }),
        false,
      ),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("실행 R-000007");
    expect(text()).toContain("실패");
    expect(text()).toContain("2030-01-02 03:04:05 UTC");
    expect(text()).toContain("2030-01-02 03:06:09 UTC");
    expect(text()).toContain("2분 4초");
    expect(text()).toContain("일시적인 문제로 실패했습니다");
    expect(text()).toContain("다시 시작해 보십시오");
    expect(text()).toContain("source_unreachable");
    expect(text()).toContain("처음 적용");
    expect(button("실행 취소")).toBeUndefined();
  });

  it("shows the kind, the start, the apply mode and the end class in easy words and keeps the end code as it is", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs/R-000007": one(
        run(7, "failed", {
          ended_at: "2030-01-02T03:06:09Z",
          end: { class: "transient", code: "source_unreachable", reason: null },
        }),
        false,
      ),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    const facts = new Map(
      [...host.querySelectorAll("dt")].map((dt) => [
        dt.textContent,
        dt.nextElementSibling?.textContent,
      ]),
    );
    expect(facts.get("종류")).toBe("전체 읽기");
    expect(facts.get("시작 방식")).toBe("직접 시작");
    expect(facts.get("적용 방식")).toBe("자동 적용");
    expect(facts.get("끝 분류")).toBe("일시적 문제");
    expect(facts.get("끝 코드")).toBe("source_unreachable");
    // The raw words of the contract are not what the person reads.
    for (const raw of ["full", "manual", "automatic", "transient"]) {
      expect(text()).not.toContain(raw);
    }
  });

  it("shows a value it has no name for as the server gave it", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs/R-000007": one(
        run(7, "failed", {
          kind: "mirror",
          trigger: "schedule",
          apply_mode: "after_review",
          ended_at: "2030-01-02T03:06:09Z",
          end: { class: "cosmic", code: "x_failed", reason: null },
        }),
        false,
      ),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    const facts = new Map(
      [...host.querySelectorAll("dt")].map((dt) => [
        dt.textContent,
        dt.nextElementSibling?.textContent,
      ]),
    );
    expect(facts.get("종류")).toBe("mirror");
    expect(facts.get("시작 방식")).toBe("schedule");
    expect(facts.get("적용 방식")).toBe("확인 뒤 적용");
    expect(facts.get("끝 분류")).toBe("cosmic");
  });

  it("says a run that a safeguard stopped is not a failure, and what to do", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs/R-000007": one(
        run(7, "canceled", {
          ended_at: "2030-01-02T03:06:09Z",
          end: { class: "product", code: "ingest_guard_stop", reason: null },
        }),
        false,
      ),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("안전장치가 멈췄습니다");
    expect(text()).toContain("처음 적용");
  });

  it("shows what the run reported: groups, datasets, the difference and the warnings in words", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs/R-000007": one(
        run(7, "succeeded", { ended_at: "2030-01-02T03:06:09Z" }),
        false,
      ),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    const datasets = host.querySelector('table[aria-label="데이터셋별 보고"]');
    expect(datasets?.textContent).toContain("ds_servers");
    expect(datasets?.textContent).toContain("끝까지 읽음");
    expect(host.querySelector('table[aria-label="차이 집계"]')?.textContent).toContain("Server");
    expect(text()).toContain("계획이 없는 소스의 참조를 살펴보지 못했습니다");
    expect(text()).toContain("새 객체");
  });

  it("says a run that has not reported yet has no report", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs/R-000007": one(
        run(7, "receiving", { report: report({ at: "", datasets: [] }) }),
        false,
      ),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("아직 보고가 없습니다");
  });

  it("says the run waits for a confirmation this screen cannot give", async () => {
    api(["operator"], { "GET /v1/sync-runs/R-000007": one(run(7, "awaiting_confirmation"), true) });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("확인을 기다립니다");
  });

  it("says the run does not exist, with a way back to the list", async () => {
    api(["viewer"], {
      "GET /v1/sync-runs/R-000099": problem(404, "not_found.resource", {
        resource: "sync-run",
        id: "99",
      }),
    });
    await show(<RunScreen id={"R-000099"} />, "#/runs/R-000099");
    expect(alerts()).toContain("실행을 찾을 수 없습니다");
    expect(host.querySelector('[role="alert"] a')?.getAttribute("href")).toBe("#/runs");
  });
});

describe("[REQ-736] cancelling a run", () => {
  const open = (cancel: boolean, patch: Record<string, unknown> = {}): Record<string, Handler> => ({
    "GET /v1/sync-runs/R-000007": one(run(7, "receiving", patch), cancel),
  });

  it("shows the cancel button only when the server says the caller may cancel", async () => {
    api(["operator"], open(true));
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(button("실행 취소")).toBeDefined();
    await act(async () => root?.unmount());
    host.remove();
    api(["viewer"], open(false));
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(button("실행 취소")).toBeUndefined();
    expect(text()).toContain("operator 역할이 있어야 합니다");
  });

  it("asks before it cancels, and sends nothing when the question is closed", async () => {
    api(["operator"], open(true));
    await show(<RunScreen id={"R-000007"} newKey={counter("cancel-key")} />, "#/runs/R-000007");
    await click(button("실행 취소"));
    expect(dialog()?.textContent).toContain("실행 R-000007을 취소할까요?");
    expect(dialog()?.textContent).toContain("되돌릴 수 없습니다");
    await click(button("닫기", dialog() ?? host));
    await settle();
    expect(dialog()).toBeNull();
    expect(calls.some((c) => c.method === "POST")).toBe(false);
  });

  it("sends the cancel with a key and says the cancel was asked for, not that the run is cancelled", async () => {
    api(["operator"], {
      ...open(true),
      "POST /v1/sync-runs/R-000007:cancel": {
        status: 202,
        body: { data: run(7, "receiving", { cancel_asked_at: "2030-01-02T03:04:09Z" }), meta },
      },
    });
    await show(<RunScreen id={"R-000007"} newKey={counter("cancel-key")} />, "#/runs/R-000007");
    await click(button("실행 취소"));
    await click(button("취소 요청 보내기", dialog() ?? host));
    await settle();
    const post = calls.find((c) => c.method === "POST");
    expect(post?.path).toBe("/v1/sync-runs/R-000007:cancel");
    expect(post?.headers["idempotency-key"]).toBe("cancel-key-0001");
    expect(dialog()).toBeNull();
    expect(host.querySelector("output")?.textContent ?? "").toBeDefined();
    const said = [...host.querySelectorAll("output")].map((o) => o.textContent).join(" ");
    expect(said).toContain("취소를 요청했습니다");
    expect(said).toContain("아직 취소된 것은 아닙니다");
    // The stage is still the one the server reported; the button is gone, so it is not sent twice.
    expect(host.querySelector("[title='receiving']")?.textContent).toBe("소스에서 받는 중");
    expect(button("실행 취소")).toBeUndefined();
  });

  it("tells a cancel that came too late: the run is already over", async () => {
    api(["operator"], {
      ...open(true),
      "POST /v1/sync-runs/R-000007:cancel": problem(409, "conflict.state_not_allowed", {
        resource: "sync-run",
        id: "7",
        stage: "succeeded",
      }),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    await click(button("실행 취소"));
    await click(button("취소 요청 보내기", dialog() ?? host));
    await settle();
    expect(alerts()).toContain("이미 끝난 실행입니다");
    expect(button("실행 취소")).toBeDefined();
  });

  it("says the operator role is needed when the server refuses the cancel with 403", async () => {
    api(["operator"], {
      ...open(true),
      "POST /v1/sync-runs/R-000007:cancel": problem(403, "permission.role_missing"),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    await click(button("실행 취소"));
    await click(button("취소 요청 보내기", dialog() ?? host));
    await settle();
    expect(alerts()).toContain("취소하려면 operator 역할이 있어야 합니다");
  });

  it("shows when the cancel was asked for, and offers no second cancel", async () => {
    api(["operator"], open(true, { cancel_asked_at: "2030-01-02T03:04:09Z" }));
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("2030-01-02 03:04:09 UTC에 요청했습니다");
    expect(button("실행 취소")).toBeUndefined();
  });
});

describe("[REQ-449] confirming or discarding a run that waits for its review", () => {
  const waiting = (
    allowed: boolean,
    patch: Record<string, unknown> = {},
  ): Record<string, Handler> => ({
    "GET /v1/sync-runs/R-000007": one(
      run(7, "awaiting_confirmation", { apply_mode: "after_review", ...patch }),
      true,
      allowed,
    ),
  });

  it("shows the buttons only when the server says the caller may answer", async () => {
    api(["operator"], waiting(true));
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(button("적용")).toBeDefined();
    expect(button("버리기")).toBeDefined();
    await act(async () => root?.unmount());
    host.remove();
    api(["viewer"], waiting(false));
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(button("적용")).toBeUndefined();
    expect(button("버리기")).toBeUndefined();
    expect(text()).toContain("operator 역할이 있어야 합니다");
  });

  it("[REQ-1844] [REQ-1859] says why the run waits for review, in Korean, when the server gives a reason", async () => {
    api(
      ["operator"],
      waiting(true, {
        apply_mode_reason: {
          code: "first_run_high_risk",
          message: "The first run of this source waits for review: a high risk grade reaches it.",
        },
      }),
    );
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("확인을 거치는 이유");
    expect(text()).toContain("위험 등급이 높은 정의가 닿는 소스의 첫 실행이라서");
    expect(text()).not.toContain("The first run of this source waits for review");
    await act(async () => root?.unmount());
    host.remove();
    api(
      ["operator"],
      waiting(true, {
        apply_mode_reason: { code: "somewhere_new", message: "A reason of a newer server." },
      }),
    );
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("A reason of a newer server.");
    await act(async () => root?.unmount());
    host.remove();
    api(["operator"], waiting(true, { apply_mode_reason: null }));
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).not.toContain("확인을 거치는 이유");
  });

  it("asks before it applies, then sends the confirm with a key", async () => {
    api(["operator"], {
      ...waiting(true),
      "POST /v1/sync-runs/R-000007:confirm": {
        status: 202,
        body: { data: run(7, "computing"), meta },
      },
    });
    await show(<RunScreen id={"R-000007"} newKey={counter("review-key")} />, "#/runs/R-000007");
    await click(button("적용"));
    expect(dialog()?.textContent).toContain("실행 R-000007을 적용할까요?");
    expect(calls.some((c) => c.method === "POST")).toBe(false);
    await click(button("적용", dialog() ?? host));
    await settle();
    const post = calls.find((c) => c.method === "POST");
    expect(post?.path).toBe("/v1/sync-runs/R-000007:confirm");
    expect(post?.headers["idempotency-key"]).toBe("review-key-0001");
    expect(dialog()).toBeNull();
  });

  it("sends the discard after the question", async () => {
    api(["operator"], {
      ...waiting(true),
      "POST /v1/sync-runs/R-000007:discard": { body: { data: run(7, "discarded"), meta } },
    });
    await show(<RunScreen id={"R-000007"} newKey={counter("review-key")} />, "#/runs/R-000007");
    await click(button("버리기"));
    expect(dialog()?.textContent).toContain("실행 R-000007을 버릴까요?");
    await click(button("버리기", dialog() ?? host));
    await settle();
    expect(calls.find((c) => c.method === "POST")?.path).toBe("/v1/sync-runs/R-000007:discard");
  });

  it("says when the difference changed after the confirm, and offers the answer again", async () => {
    api(["operator"], waiting(true, { review: { round: 2, changed: true } }));
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    expect(text()).toContain("차이가 달라져 적용하지 않았습니다");
    expect(button("적용")).toBeDefined();
  });

  it("tells a confirm that the KG is busy with another run", async () => {
    api(["operator"], {
      ...waiting(true),
      "POST /v1/sync-runs/R-000007:confirm": problem(409, "conflict.state_not_allowed", {
        resource: "sync-run",
        id: "7",
        reason: "kg_busy",
      }),
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    await click(button("적용"));
    await click(button("적용", dialog() ?? host));
    await settle();
    expect(alerts()).toContain("KG가 다른 실행 중입니다");
  });
});

describe("[REQ-736] a run that is going on is read again until it is over", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  it("reads every few seconds, says each change of stage in a live region, and stops at the end", async () => {
    const stages = ["receiving", "computing", "succeeded", "succeeded"];
    let n = 0;
    api(["viewer"], {
      "GET /v1/sync-runs/R-000007": () => {
        const stage = stages[Math.min(n++, stages.length - 1)] as string;
        return one(
          run(7, stage, stage === "succeeded" ? { ended_at: "2030-01-02T03:06:09Z" } : {}),
          false,
        );
      },
    });
    await show(<RunScreen id={"R-000007"} />, "#/runs/R-000007");
    await wait(0);
    const reads = () => calls.filter((c) => c.path === "/v1/sync-runs/R-000007").length;
    expect(reads()).toBe(1);
    const live = host.querySelector("output.sr-only") as HTMLElement;
    expect(live.textContent).toBe("");
    await wait(3000);
    expect(reads()).toBe(2);
    expect(live.textContent).toContain("이전: 소스에서 받는 중, 지금: 계산하는 중");
    await wait(3000);
    expect(reads()).toBe(3);
    expect(live.textContent).toContain("지금: 성공");
    expect(text()).toContain("성공했습니다");
    await wait(30000);
    expect(reads()).toBe(3);
  });

  it("reads the sources again while the last run of one is open, and stops when it is over", async () => {
    let n = 0;
    api(["viewer"], {
      "GET /v1/sources": () =>
        sources(
          source({
            last_run: {
              id: "R-000005",
              kg: "main",
              stage: ++n < 2 ? "applying" : "succeeded",
              started_at: "2030-01-02T03:04:05Z",
              ended_at: null,
            },
          }),
        ),
    });
    await show(<RunsScreen onOpenRun={() => {}} />);
    await wait(0);
    const reads = () => calls.filter((c) => c.path === "/v1/sources").length;
    expect(reads()).toBe(1);
    await wait(3000);
    expect(reads()).toBe(2);
    expect(text()).toContain("성공");
    await wait(30000);
    expect(reads()).toBe(2);
  });
});
