import { describe, expect, test } from "vitest";
import { API_CONFIG, healthyContract } from "../test-support/api-fixture";
import { checkServer, readServed, type ServedRoute } from "./api-server";

const doc = healthyContract();
const SERVED: ServedRoute[] = [
  { method: "GET", path: "/v1/things", roles: ["read"], safe: true },
  { method: "GET", path: "/v1/health/live", roles: ["anonymous"], safe: true },
  { method: "PATCH", path: "/v1/things/{thing_id}", roles: ["read"], safe: false },
  { method: "POST", path: "/v1/things/{thing_id}:approve", roles: ["read"], safe: false },
  { method: "POST", path: "/v1/kgs/{kg}/questions/{question_name}", roles: ["read"], safe: true },
];

const codes = (routes: ServedRoute[]): string[] =>
  checkServer(API_CONFIG, doc, () => ({ routes })).map((v) => v.code);

describe("the server serves exactly what the contract says [REQ-143]", () => {
  test("equal routes and roles pass", () => {
    expect(codes(SERVED)).toEqual([]);
  });

  test("a route only the contract has, only the server has, or with other roles fails", () => {
    expect(codes(SERVED.slice(1))).toEqual(["API050"]);
    expect(
      codes([...SERVED, { method: "GET", path: "/v1/extra", roles: ["read"], safe: true }]),
    ).toEqual(["API050"]);
    expect(
      codes([
        { method: "GET", path: "/v1/things", roles: ["admin"], safe: true },
        ...SERVED.slice(1),
      ]),
    ).toEqual(["API052"]);
    const [shown] = checkServer(API_CONFIG, doc, () => ({ routes: SERVED.slice(1) }));
    expect(shown?.message).toContain("GET /v1/things");
  });

  test("API053: the server and the contract disagree on whether a route is safe", () => {
    const wrong = SERVED.map((r) =>
      r.path === "/v1/things/{thing_id}:approve" ? { ...r, safe: true } : r,
    );
    expect(codes(wrong)).toEqual(["API053"]);
    const hidden = SERVED.map((r) => (r.path.includes("questions") ? { ...r, safe: false } : r));
    expect(codes(hidden)).toEqual(["API053"]);
  });

  test("API053: the server and the contract disagree on whether a POST is kept once by its own id", () => {
    const config = { ...API_CONFIG, own_id_posts: ["POST /v1/things/{thing_id}:approve"] };
    const found = (routes: ServedRoute[]) =>
      checkServer(config, doc, () => ({ routes })).map((v) => v.code);
    expect(found(SERVED)).toEqual(["API053"]);
    const both = SERVED.map((r) =>
      r.path === "/v1/things/{thing_id}:approve" ? { ...r, ownId: true } : r,
    );
    expect(found(both)).toEqual([]);
    expect(codes(both)).toEqual(["API053"]);
  });

  test("API053: safe_posts names an operation the contract does not have", () => {
    const config = { ...API_CONFIG, safe_posts: { question: ["POST /v1/nowhere"] } };
    const found = checkServer(config, doc, () => ({ routes: SERVED }));
    expect(found.map((v) => v.code)).toContain("API053");
    expect(found.some((v) => v.message.includes("POST /v1/nowhere"))).toBe(true);
  });

  test("a server whose routes cannot be listed fails", () => {
    const [found] = checkServer(API_CONFIG, doc, () => ({ error: "go: no such file" }));
    expect(found?.code).toBe("API051");
    expect(found?.message).toContain("no such file");
  });

  test("the output of the routes command is read", () => {
    const text = JSON.stringify({
      routes: [{ method: "GET", path: "/v1/x", roles: ["read"], safe: true }, {}],
    });
    expect(readServed(text)).toEqual([
      { method: "GET", path: "/v1/x", roles: ["read"], safe: true, ownId: false },
      { method: "", path: "", roles: [], safe: false, ownId: false },
    ]);
    expect(readServed("{}")).toBeNull();
    expect(readServed("nope")).toBeNull();
  });
});
