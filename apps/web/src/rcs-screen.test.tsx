// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { connection } from "./data";
import { KgsScreen } from "./screens";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;
let host: HTMLElement;

function stubApi(status: number, body: unknown): void {
  vi.stubGlobal(
    "fetch",
    async () =>
      new Response(JSON.stringify(body), {
        status,
        headers: {
          "Content-Type": status >= 400 ? "application/problem+json" : "application/json",
        },
      }),
  );
}

async function show(): Promise<string> {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  await act(async () => root?.render(<KgsScreen />));
  for (let i = 0; i < 8; i++)
    await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
  return host.textContent ?? "";
}

beforeEach(() => connection.setToken("tok"));
afterEach(async () => {
  await act(async () => root?.unmount());
  root = undefined;
  host?.remove();
  vi.unstubAllGlobals();
  connection.clear();
});

// [REQ-1861] [REQ-1867] The KG list is the one list shape (data[] and meta), and a KG shows both its id and its alias.
describe("[REQ-1861] the screens read the one list shape and the one error body", () => {
  it("shows the id and the alias of every KG from data[]", async () => {
    stubApi(200, {
      data: [
        {
          id: "kg-0123456789abcdef",
          alias: "main",
          name: "main-kg",
          role: "production",
          state: "serving",
          head_change_seq: 3,
          created_at: "2030-01-02T03:04:05Z",
        },
      ],
      meta: {
        trace_id: "tr-1",
        result_complete: {
          returned: 1,
          total: 1,
          truncated: false,
          reason: null,
          next_cursor: null,
        },
      },
    });
    const text = await show();
    expect(text).toContain("kg-0123456789abcdef");
    expect(text).toContain("main");
    expect(host.querySelector('a[href^="#/"]')).not.toBeNull();
  });

  it("shows what to do from the fix of the one error body", async () => {
    stubApi(500, {
      type: "/v1/problems/novel.something_new",
      title: "Server error",
      status: 500,
      detail: "The server failed.",
      code: "novel.something_new",
      trace_id: "tr-2",
      fix: "Try again; if it fails again, give the trace id to the operator.",
    });
    const text = await show();
    expect(text).toContain("tr-2");
    expect(text).toContain("Try again");
  });
});
