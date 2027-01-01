// @vitest-environment happy-dom

import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { connection, runWarningName, sampledDatasets } from "./data";
import { RunScreen } from "./screens";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// ---- a small fake of the API for the run screen: the outcome of a run as the server gives it (ADR-0250) ----

interface Reply {
  readonly status?: number;
  readonly body?: unknown;
}

function stubApi(routes: Record<string, Reply>): void {
  vi.stubGlobal("fetch", async (input: RequestInfo | URL, init?: RequestInit) => {
    const [pathname = ""] = String(input).split("?");
    const reply = routes[`${init?.method ?? "GET"} ${pathname}`] ?? {
      status: 404,
      body: {
        type: "/v1/problems/not_found.resource",
        title: "Not found",
        detail: "Problem",
        code: "not_found.resource",
        fix: "Fix it.",
        status: 404,
        trace_id: "tr-1",
        params: { resource: "route" },
      },
    };
    return new Response(JSON.stringify(reply.body), {
      status: reply.status ?? 200,
      headers: {
        "Content-Type":
          reply.status && reply.status >= 400 ? "application/problem+json" : "application/json",
      },
    });
  });
}

const meta = { trace_id: "tr-1" };

const who = (roles: string[]): Reply => ({
  body: {
    data: { subject: { id: "u1", kind: "person", display_name: "U", roles }, token: null },
    meta,
  },
});

const sample = (line: number, patch: Record<string, unknown> = {}) => ({
  kind: "unreadable_line",
  line,
  column: "asset_id",
  code: "missing_natural_key",
  text: `the natural key column "asset_id" is empty (line ${line})`,
  ...patch,
});

const dataset = (patch: Record<string, unknown> = {}) => ({
  dataset: "ds_racks",
  pages: 1,
  records: 2,
  unreadable: 12,
  skipped: 0,
  coverage: "complete",
  added: 2,
  modified: 0,
  unchanged: 0,
  deleted: 0,
  unseen: 0,
  returned: 0,
  duplicates: 0,
  released: 0,
  fates: { used: 2, filtered: 0, problem: 0, unused: 0 },
  samples: { shown: true, count: 3, items: [sample(4), sample(5), sample(6)] },
  ...patch,
});

const report = (datasets: unknown[]) => ({
  at: "2030-01-02T03:06:09Z",
  coverage: { complete: 1, seen_only: 0, incomplete: 0 },
  datasets,
  identify: {},
  expand: {},
  recompute: {},
  links: {},
  isolate: {},
  diff: { rows: 0, chunks: 0, fingerprint: "0123456789ab", retired_objects: 0, tally: [] },
  problems: [],
  other_sources: [],
  warnings: [],
});

const CAUSE = "the source refused the credentials (401) (auth_rejected, 192.0.2.7:443, status 401)";

const run = (stage: string, patch: Record<string, unknown> = {}) => ({
  id: "R-000007",
  kg: "main",
  source_id: "src_a",
  kind: "full",
  trigger: "manual",
  apply_mode: "auto",
  stage,
  started_at: "2030-01-02T03:04:05Z",
  updated_at: "2030-01-02T03:04:06Z",
  ended_at: "2030-01-02T03:06:09Z",
  end: null,
  accept: [],
  cancel_asked_at: null,
  guard: [],
  report: report([]),
  warnings: [],
  ...patch,
});

const failed = (cause: Record<string, unknown> | null) =>
  run("failed", {
    end: {
      class: "config",
      code: "source_auth_failed",
      reason: "the source refused the credentials",
      cause,
    },
  });

function api(roles: string[], r: unknown): void {
  stubApi({
    "GET /v1/tokens/current": who(roles),
    "GET /v1/sync-runs/R-000007": {
      body: {
        data: r,
        meta: {
          ...meta,
          allowed_actions: [{ action: "cancel", allowed: false, reason_code: null }],
        },
      },
    },
    "GET /v1/sync-runs": {
      body: {
        data: [],
        meta: {
          ...meta,
          result_complete: { next_cursor: null, reason: null, returned: 0, truncated: false },
        },
      },
    },
    "GET /v1/kgs/main/sources/src_a/record-problems": {
      body: {
        data: [],
        meta: {
          ...meta,
          result_complete: {
            total: 0,
            returned: 0,
            truncated: false,
            reason: null,
            next_cursor: null,
          },
        },
      },
    },
  });
}

let root: Root | undefined;
let host: HTMLElement;

async function show(node: ReactElement): Promise<void> {
  globalThis.location.hash = "#/runs/R-000007";
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => root?.render(node));
  for (let i = 0; i < 10; i++) {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

const text = (): string => host.textContent ?? "";

beforeEach(() => {
  connection.setToken("tok");
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = undefined;
  host?.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
  connection.clear();
  globalThis.location.hash = "";
});

describe("[REQ-1808] why a run ended and the lines it could not read", () => {
  it("says the cause of a run that failed, with the sub-code, where it went and the status", async () => {
    api(["viewer", "editor"], failed({ code: "source_auth_failed", text: CAUSE, shown: true }));
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("끝 원인");
    expect(text()).toContain(CAUSE);
  });

  it("tells a reader who may not inspect the sources that there is a cause and who may read it, without the words", async () => {
    api(["viewer"], failed({ code: "source_auth_failed", text: null, shown: false }));
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("끝 원인");
    expect(text()).toContain("소스를 살펴볼 수 있는 역할");
    expect(text()).not.toContain("auth_rejected");
  });

  it("shows no cause row for a run that has none", async () => {
    api(["viewer", "editor"], run("succeeded"));
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).not.toContain("끝 원인");
  });

  it("names the first lines a dataset could not read with their reasons and counts the rest", async () => {
    api(["viewer", "editor"], run("succeeded", { report: report([dataset()]) }));
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("읽지 못한 줄");
    expect(text()).toContain("ds_racks");
    expect(text()).toContain("12줄을 읽지 못했습니다");
    expect(text()).toContain("missing_natural_key");
    expect(text()).toContain('the natural key column "asset_id" is empty (line 5)');
    expect(text()).toContain("나머지 9줄이 더 있습니다");
  });

  it("says that the reasons are not shown to a reader who may not inspect the sources, and still counts the lines", async () => {
    api(
      ["viewer"],
      run("succeeded", {
        report: report([dataset({ samples: { shown: false, count: 3, items: [] } })]),
      }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("12줄을 읽지 못했습니다");
    expect(text()).toContain("소스를 살펴볼 수 있는 역할");
    expect(text()).not.toContain("natural key column");
  });

  it("leaves a dataset that read every line out of the section", async () => {
    api(
      ["viewer", "editor"],
      run("succeeded", { report: report([dataset({ unreadable: 0, samples: undefined })]) }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).not.toContain("읽지 못한 줄");
  });
});

describe("[REQ-1957] the numbers of a run report", () => {
  it("says that they are of what this run looked at again and not totals of the KG", async () => {
    api(["viewer", "editor"], run("succeeded", { report: report([dataset()]) }));
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("이 실행이 다시 본 범위의 수이고 KG 전체의 합이 아닙니다");
    expect(text()).toContain("레코드 문제 목록");
  });
});

describe("[REQ-1812] the warnings of a run, as the server gives them", () => {
  const copyFailed = (cause: Record<string, unknown> | null, dataset: string | null = null) => ({
    code: "graph_copy_failed",
    dataset,
    cause,
  });

  it("says that the copy into FalkorDB failed after a run that succeeded, with the words of why", async () => {
    api(
      ["viewer", "editor"],
      run("succeeded", {
        warnings: [
          copyFailed({ code: "falkor_unreachable", text: "FalkorDB did not answer", shown: true }),
        ],
      }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("실행 중이나 끝난 뒤에 아래 일이 잘못됐지만");
    expect(text()).toContain("FalkorDB로 복사하지 못했습니다");
    expect(text()).toContain("FalkorDB did not answer");
  });

  it("does not show the words to a reader the server did not give them to", async () => {
    api(
      ["viewer"],
      run("succeeded", {
        warnings: [copyFailed({ code: "falkor_unreachable", text: null, shown: false })],
      }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("FalkorDB로 복사하지 못했습니다");
    expect(text()).toContain("소스를 살펴볼 수 있는 역할");
  });

  it("names the dataset of a warning that is about one dataset", async () => {
    api(
      ["viewer", "editor"],
      run("succeeded", {
        warnings: [{ code: "incomplete_capture", dataset: "ds_racks", cause: null }],
      }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("ds_racks");
    expect(text()).toContain("incomplete_capture");
  });

  it("tells which dataset did not send some values of the steps before, how many, and why", async () => {
    api(
      ["viewer", "editor"],
      run("succeeded", {
        warnings: [
          {
            code: "values_not_sent",
            dataset: "ds_drives",
            cause: {
              code: "values_not_sent",
              text: "4 values were not sent in a request: a value has a slash; take the last part with the transform last_segment",
              shown: true,
            },
          },
        ],
      }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("ds_drives");
    expect(text()).toContain("다음 요청에 보내지 못해");
    expect(text()).toContain("4 values were not sent in a request");
    expect(text()).toContain("last_segment");
  });

  it("does not show why values were not sent to a reader the server did not give the words to", async () => {
    api(
      ["viewer"],
      run("succeeded", {
        warnings: [
          {
            code: "values_not_sent",
            dataset: "ds_drives",
            cause: { code: "values_not_sent", text: null, shown: false },
          },
        ],
      }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("ds_drives");
    expect(text()).toContain("다음 요청에 보내지 못해");
    expect(text()).toContain("소스를 살펴볼 수 있는 역할");
    expect(text()).not.toContain("last_segment");
  });

  it("tells which dataset the source slowed down, with the numbers the server gave", async () => {
    api(
      ["viewer", "editor"],
      run("succeeded", {
        warnings: [
          {
            code: "rate_reduced",
            dataset: "ds_drives",
            cause: {
              code: "rate_reduced",
              text: "the source asked the read to slow down: 2 answers of 429 or 503, the first was 429",
              shown: true,
            },
          },
        ],
      }),
    );
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).toContain("ds_drives");
    expect(text()).toContain("읽는 속도를 줄였습니다");
    expect(text()).toContain("2 answers of 429 or 503");
  });

  it("has no warnings section when the run has none", async () => {
    api(["viewer", "editor"], run("succeeded"));
    await show(<RunScreen id={"R-000007"} />);
    expect(text()).not.toContain("실행 중이나 끝난 뒤에 아래 일이 잘못됐지만");
  });
});

describe("[REQ-1812] the parts that name what the server gave", () => {
  it("lists the datasets that have samples, in the order of the report, and leaves the samples as they are", () => {
    const given = report([
      dataset(),
      dataset({ dataset: "ds_x", unreadable: 0, samples: undefined }),
    ]);
    const sets = sampledDatasets(given as never);
    expect(
      sets.map((s) => [s.dataset, s.unreadable, s.samples.items.length, s.samples.shown]),
    ).toEqual([["ds_racks", 12, 3, true]]);
  });

  it("names a code of a warning and gives the code itself when it has no words", () => {
    expect(runWarningName({ code: "graph_copy_failed" })).toContain("FalkorDB");
    expect(runWarningName({ code: "values_not_sent" })).toContain("보내지 못해");
    expect(runWarningName({ code: "rate_reduced" })).toContain("속도를 줄였습니다");
    expect(runWarningName({ code: "something_new" })).toBe("something_new");
  });
});
