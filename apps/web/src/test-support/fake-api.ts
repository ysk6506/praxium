/** A fake API for tests: answers by `METHOD path`, records what was asked. Installed as the global `fetch`. */
import { vi } from "vitest";

export interface Asked {
  readonly method: string;
  readonly path: string;
  readonly search: string;
  readonly body: unknown;
  readonly authorization: string | null;
  /** Every header of the request, by lower-case name. */
  readonly headers: Readonly<Record<string, string>>;
}

export interface Reply {
  status?: number;
  body?: unknown;
  problem?: boolean;
  /** Headers of the answer, such as `ETag`. */
  headers?: Record<string, string>;
}
export type Answer = Reply | (() => Reply);

export function fakeApi(routes: Record<string, Answer>): { asked: Asked[]; restore: () => void } {
  const asked: Asked[] = [];
  vi.stubGlobal(
    "fetch",
    async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = new URL(String(input), "http://fake");
      const method = init?.method ?? "GET";
      const headers = new Headers(init?.headers);
      asked.push({
        method,
        path: url.pathname,
        search: decodeURIComponent(url.search),
        body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
        authorization: headers.get("Authorization"),
        headers: Object.fromEntries(
          [...headers.entries()].map(([name, value]) => [name.toLowerCase(), value]),
        ),
      });
      let answer = routes[`${method} ${url.pathname}`];
      if (typeof answer === "function") answer = answer();
      if (answer === undefined) {
        return new Response(
          JSON.stringify({
            type: "/v1/problems/not_found.resource",
            title: "Not found",
            detail: "Not found",
            code: "not_found.resource",
            fix: "Check the id.",
            status: 404,
            trace_id: "tr-t",
          }),
          {
            status: 404,
            headers: { "Content-Type": "application/json" },
          },
        );
      }
      const type = answer.problem ? "application/problem+json" : "application/json";
      return new Response(JSON.stringify(answer.body), {
        status: answer.status ?? 200,
        headers: { "Content-Type": type, ...answer.headers },
      });
    },
  );
  return { asked, restore: () => vi.unstubAllGlobals() };
}

export const problem = (status: number, code: string, title = "Problem"): Reply => ({
  status,
  problem: true,
  body: {
    type: `/v1/problems/${code}`,
    title,
    detail: title,
    code,
    fix: "Fix it.",
    status,
    trace_id: "tr-test",
  },
});
