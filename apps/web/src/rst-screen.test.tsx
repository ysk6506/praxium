// @vitest-environment happy-dom

import { act, type ReactElement } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { connection } from "./data";
import { KgsScreen, RunScreen } from "./screens";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The writes the screens got in ADR-0254: making an empty KG, asking to delete one, and running a run again.

// ---- a small fake of the API and a way to draw and touch the screens (screens may not import test-support) ----

interface Asked {
  readonly method: string;
  readonly path: string;
  readonly search: string;
  readonly body: unknown;
  readonly headers: Readonly<Record<string, string>>;
}
interface Answer {
  readonly status?: number;
  readonly body?: unknown;
  readonly headers?: Record<string, string>;
}

function fakeApi(routes: Record<string, Answer>): { asked: Asked[] } {
  const asked: Asked[] = [];
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const [pathname = "", ...rest] = String(input).split("?");
    const method = init?.method ?? "GET";
    const headers = new Headers(init?.headers);
    asked.push({
      method,
      path: pathname,
      search: decodeURIComponent(rest.length === 0 ? "" : `?${rest.join("?")}`),
      body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
      headers: Object.fromEntries([...headers.entries()].map(([k, v]) => [k.toLowerCase(), v])),
    });
    const answer = routes[`${method} ${pathname}`];
    if (answer === undefined) {
      return new Response(
        JSON.stringify({
          type: "/v1/problems/not_found.resource",
          title: "Not found",
          detail: "Not found",
          code: "not_found.resource",
          fix: "Check the id.",
          status: 404,
          trace_id: "tr-1",
        }),
        { status: 404, headers: { "Content-Type": "application/problem+json" } },
      );
    }
    return new Response(JSON.stringify(answer.body), {
      status: answer.status ?? 200,
      headers: { "Content-Type": "application/json", ...answer.headers },
    });
  });
  return { asked };
}

async function render(
  node: ReactElement,
): Promise<{ container: HTMLElement; unmount(): Promise<void> }> {
  const container = document.createElement("div");
  document.body.appendChild(container);
  const root = createRoot(container);
  await act(async () => root.render(node));
  return {
    container,
    unmount: async () => {
      await act(async () => root.unmount());
      container.remove();
    },
  };
}

async function settle(times = 5): Promise<void> {
  for (let i = 0; i < times; i++)
    await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
}

async function click(element: Element): Promise<void> {
  await act(async () => {
    element.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
  });
}

const meta = { trace_id: "tr-1" };

const who = (roles: string[]): Answer => ({
  body: {
    data: { subject: { id: "u1", kind: "person", display_name: "U", roles }, token: null },
    meta,
  },
});

const kg = (patch: Record<string, unknown> = {}) => ({
  id: "kg-0000000000000001",
  alias: "main",
  name: "main",
  role: "production",
  state: "serving",
  created_at: "2030-01-02T03:04:05Z",
  head_change_seq: 4,
  hash_key: { generation: 2, needs_rekey: false },
  deletion: null,
  ...patch,
});

const list = (rows: unknown[]): Answer => ({
  body: {
    data: rows,
    meta: {
      ...meta,
      result_complete: { next_cursor: null, reason: null, returned: rows.length, truncated: false },
    },
  },
});

async function typeInto(element: HTMLInputElement, text: string): Promise<void> {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(element, text);
    element.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

const button = (root: ParentNode, label: string): HTMLButtonElement =>
  [...root.querySelectorAll("button")].find((b) =>
    b.textContent?.includes(label),
  ) as HTMLButtonElement;

const field = (root: ParentNode, label: string): HTMLInputElement => {
  const text = [...root.querySelectorAll("label")].find((l) => l.textContent?.includes(label));
  return (text?.control ?? root.querySelector(`input[aria-label*="${label}"]`)) as HTMLInputElement;
};

async function submit(root: ParentNode, label: string): Promise<void> {
  await act(async () => {
    (root.querySelector(`form[aria-label="${label}"]`) as HTMLFormElement).dispatchEvent(
      new Event("submit", { bubbles: true, cancelable: true }),
    );
  });
  await settle();
}

beforeEach(() => connection.setToken("tok"));
afterEach(() => {
  vi.unstubAllGlobals();
  connection.clear();
  document.body.innerHTML = "";
  globalThis.location.hash = "";
});

describe("[REQ-1890] the KG list makes a KG", () => {
  it("gives the admin a form that sends the name and the role, and reads the list again", async () => {
    const api = fakeApi({
      "GET /v1/tokens/current": who(["viewer", "admin"]),
      "GET /v1/kgs": list([kg()]),
      "POST /v1/kgs": {
        status: 201,
        body: { data: kg({ alias: "scratch", name: "scratch", role: "test" }), meta },
      },
    });
    const view = await render(<KgsScreen />);
    await settle();
    await typeInto(field(view.container, "이름"), "scratch");
    await submit(view.container, "새 KG 만들기");
    const post = api.asked.find((a) => a.method === "POST");
    expect(post?.path).toBe("/v1/kgs");
    expect(post?.body).toEqual({ name: "scratch", role: "test" });
    expect(post?.headers["idempotency-key"]).toBeTruthy();
    expect(view.container.textContent).toContain("KG를 만들었습니다");
    expect(
      api.asked.filter((a) => a.method === "GET" && a.path === "/v1/kgs").length,
    ).toBeGreaterThan(1);
    await view.unmount();
  });

  it("refuses a name the server would refuse, before anything is sent", async () => {
    const api = fakeApi({ "GET /v1/tokens/current": who(["admin"]), "GET /v1/kgs": list([kg()]) });
    const view = await render(<KgsScreen />);
    await settle();
    await typeInto(field(view.container, "이름"), "Not Valid");
    await submit(view.container, "새 KG 만들기");
    expect(api.asked.some((a) => a.method === "POST")).toBe(false);
    expect(view.container.textContent).toContain("규칙에 맞지 않습니다");
    await view.unmount();
  });

  it("shows no form to someone who is not an admin", async () => {
    fakeApi({ "GET /v1/tokens/current": who(["viewer", "operator"]), "GET /v1/kgs": list([kg()]) });
    const view = await render(<KgsScreen />);
    await settle();
    expect(view.container.textContent).not.toContain("새 KG");
    expect(button(view.container, "지우기 요청")).toBeUndefined();
    await view.unmount();
  });
});

describe("[REQ-1891] the KG list asks to delete a KG", () => {
  it("sends nothing until the name is typed again, then sends the version it read and the name", async () => {
    const api = fakeApi({
      "GET /v1/tokens/current": who(["admin"]),
      "GET /v1/kgs": list([kg()]),
      "GET /v1/kgs/main": { body: { data: kg(), meta }, headers: { ETag: '"kg-3"' } },
      "DELETE /v1/kgs/main": {
        status: 202,
        body: {
          data: {
            id: "KD-000001",
            state: "awaiting_approval",
            kg: { id: "kg-0000000000000001", name: "main" },
          },
          meta,
        },
      },
    });
    const view = await render(<KgsScreen />);
    await settle();
    await click(button(view.container, "지우기 요청"));
    await typeInto(field(view.container, "다시 입력"), "mai");
    await submit(view.container, "KG main 지우기 요청");
    expect(api.asked.some((a) => a.method === "DELETE")).toBe(false);
    await typeInto(field(view.container, "다시 입력"), "main");
    await submit(view.container, "KG main 지우기 요청");
    const del = api.asked.find((a) => a.method === "DELETE");
    expect(del?.search).toContain("confirm=main");
    expect(del?.headers["if-match"]).toBe('"kg-3"');
    expect(view.container.textContent).toContain("KD-000001");
    expect(view.container.textContent).toContain("승인을 기다립니다");
    await view.unmount();
  });

  it("shows the request that waits instead of the button", async () => {
    fakeApi({
      "GET /v1/tokens/current": who(["admin"]),
      "GET /v1/kgs": list([kg({ deletion: { id: "KD-000002", state: "awaiting_approval" } })]),
    });
    const view = await render(<KgsScreen />);
    await settle();
    expect(view.container.textContent).toContain("지우기 요청 KD-000002");
    expect(button(view.container, "지우기 요청")).toBeUndefined();
    await view.unmount();
  });
});

describe("[REQ-1898] a run that is over is run again", () => {
  const run = (stage: string) => ({
    id: "R-000007",
    kg: "main",
    source_id: "src_a",
    kind: "full",
    trigger: "manual",
    apply_mode: "auto",
    stage,
    started_at: "2030-01-02T03:04:05Z",
    updated_at: "2030-01-02T03:04:06Z",
    ended_at: stage === "succeeded" ? "2030-01-02T03:06:09Z" : null,
    end: null,
    accept: [],
    cancel_asked_at: null,
    guard: [],
    report: {
      at: null,
      coverage: { complete: 0, seen_only: 0, incomplete: 0 },
      datasets: [],
      identify: {},
      expand: {},
      recompute: {},
      links: {},
      isolate: {},
      diff: { rows: 0, chunks: 0, fingerprint: "", retired_objects: 0, tally: [] },
      problems: [],
      other_sources: [],
      warnings: [],
    },
    warnings: [],
  });
  // the server says what may be done now; the screen does not work it out from the roles and the stage
  const routes = (roles: string[], stage: string, rerun: boolean): Record<string, Answer> => ({
    "GET /v1/tokens/current": who(roles),
    "GET /v1/sync-runs/R-000007": {
      body: {
        data: run(stage),
        meta: {
          ...meta,
          allowed_actions: [
            { action: "cancel", allowed: false, reason_code: "conflict.state_not_allowed" },
            {
              action: "rerun",
              allowed: rerun,
              reason_code: rerun ? null : "permission.role_missing",
            },
          ],
        },
      },
    },
    "GET /v1/sync-runs": list([]),
    "POST /v1/sync-runs/R-000007:rerun": {
      status: 202,
      body: {
        data: { ...run("receiving"), id: "R-000008" },
        meta: { ...meta, rerun_of: "R-000007", allowed_actions: [] },
      },
    },
  });

  it("offers it when the answer allows it, sends it, and opens the new run", async () => {
    const api = fakeApi(routes(["viewer", "operator"], "succeeded", true));
    const view = await render(<RunScreen id={"R-000007"} />);
    await settle();
    await click(button(view.container, "다시 실행"));
    await settle();
    expect(
      api.asked.some((a) => a.method === "POST" && a.path === "/v1/sync-runs/R-000007:rerun"),
    ).toBe(true);
    expect(globalThis.location.hash).toBe("#/runs/R-000008");
    await view.unmount();
  });

  it("does not offer it when the answer does not allow it, whatever the roles and the stage say", async () => {
    fakeApi(routes(["viewer", "operator"], "succeeded", false));
    const refused = await render(<RunScreen id={"R-000007"} />);
    await settle();
    expect(button(refused.container, "다시 실행")).toBeUndefined();
    await refused.unmount();
    vi.unstubAllGlobals();
    fakeApi(routes(["viewer", "operator"], "receiving", false));
    const running = await render(<RunScreen id={"R-000007"} />);
    await settle();
    expect(button(running.container, "다시 실행")).toBeUndefined();
    await running.unmount();
  });

  it("offers it to whoever the answer allows, without looking at the roles", async () => {
    fakeApi(routes(["viewer"], "succeeded", true));
    const view = await render(<RunScreen id={"R-000007"} />);
    await settle();
    expect(button(view.container, "다시 실행")).toBeDefined();
    await view.unmount();
  });
});
