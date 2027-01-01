import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, test } from "vitest";
import { findRoot } from "../common";
import {
  API_CONFIG,
  apiRepo,
  FEATURE_TABLE,
  healthyContract,
  PLANNED,
} from "../test-support/api-fixture";
import { loadApiConfig } from "./api-config";
import { checkRoutes, readPlanned, readTable } from "./api-routes";

const run = (files: Record<string, string> = {}) =>
  checkRoutes(apiRepo(files), API_CONFIG, healthyContract());
const codes = (files: Record<string, string> = {}): string[] =>
  [...new Set(run(files).map((v) => v.code))].sort();
const planned = (routes: object[]): string => JSON.stringify({ version: 1, routes });
const entry = (over: object = {}): object => ({
  method: "GET",
  path: "/v1/later",
  feature: "x",
  adr: "ADR-0001",
  phase: "alpha-2",
  status: "planned",
  ...over,
});

describe("the table, the contract and the planned registry agree [REQ-143]", () => {
  test("consistent files pass", () => {
    expect(run()).toEqual([]);
  });

  test("the table is read from its second column: absolute spans only", () => {
    const table = readTable(FEATURE_TABLE);
    expect(table.problems).toEqual([]);
    expect(table.routes.map((r) => `${r.method} ${r.path}`)).toEqual([
      "GET /v1/things",
      "PATCH /v1/things/{thing_id}",
      "POST /v1/things/{thing_id}:approve",
      "GET /v1/health/live",
      "POST /v1/kgs/{kg}/questions/{question_name}",
      "GET /v1/later",
      "POST /v1/later",
    ]);
    expect(
      readTable(
        "| 기능 | 길 |\n|---|---|\n| a `GET /v1/x` | prose `GET /v1/y?since=` and `meta.x` |",
      ).routes,
    ).toEqual([{ method: "GET", path: "/v1/y", line: 3 }]);
  });

  test.each([
    ["a shorthand span", "`GET /v1/things`, `.../{id}`"],
    ["a bare path", "`GET /v1/things`, `/v1/other`"],
    ["a lone action", "`GET /v1/things`, `:approve`"],
    ["a span with a method and no path", "`GET`"],
  ])("API045: %s", (_name, cell) => {
    const table = FEATURE_TABLE.replace(
      "`GET, POST /v1/later`",
      `${cell}, \`GET, POST /v1/later\``,
    );
    expect(codes({ [API_CONFIG.feature_routes]: table })).toContain("API045");
  });

  test("API040: a route of the table that is neither specified nor planned", () => {
    expect(
      codes({
        [API_CONFIG.feature_routes]: FEATURE_TABLE.replace(
          "GET, POST /v1/later",
          "GET, POST /v1/later`, `GET /v1/lost",
        ),
      }),
    ).toEqual(["API040"]);
  });

  test("API041: a specified operation that is not in the table", () => {
    expect(
      codes({ [API_CONFIG.feature_routes]: FEATURE_TABLE.replace("`GET /v1/things`, ", "") }),
    ).toEqual(["API041"]);
  });

  test("API042: a planned route that is not in the table", () => {
    expect(
      codes({
        [API_CONFIG.planned]: planned([
          entry(),
          entry({ method: "POST" }),
          entry({ path: "/v1/ghost" }),
        ]),
      }),
    ).toEqual(["API042"]);
  });

  test("API043: a route that is both specified and planned", () => {
    expect(
      codes({
        [API_CONFIG.planned]: planned([
          entry({ path: "/v1/things" }),
          entry(),
          entry({ method: "POST" }),
        ]),
      }),
    ).toEqual(["API043"]);
  });

  test.each([
    ["a repeated route", [entry(), entry(), entry({ method: "POST" })]],
    ["an unknown phase", [entry({ phase: "someday" }), entry({ method: "POST" })]],
    ["a status other than planned", [entry({ status: "done" }), entry({ method: "POST" })]],
    ["an ADR that does not exist", [entry({ adr: "ADR-9999" }), entry({ method: "POST" })]],
    ["no feature", [entry({ feature: "" }), entry({ method: "POST" })]],
    ["a bad method", [entry({ method: "FETCH" }), entry({ method: "POST" })]],
  ])("API044: %s", (_name, routes) => {
    expect(codes({ [API_CONFIG.planned]: planned(routes) })).toContain("API044");
  });

  test("API044: a missing or broken registry, API040: a missing table", () => {
    expect(codes({ [API_CONFIG.planned]: "not json" })).toEqual(["API044"]);
    expect(
      checkRoutes(apiRepo(), { ...API_CONFIG, planned: "nowhere.json" }, healthyContract())[0]
        ?.code,
    ).toBe("API044");
    expect(
      checkRoutes(apiRepo(), { ...API_CONFIG, feature_routes: "nowhere.md" }, healthyContract())[0]
        ?.code,
    ).toBe("API040");
    expect(
      checkRoutes(apiRepo(), { ...API_CONFIG, adr_dir: "nowhere" }, healthyContract()).map(
        (v) => v.code,
      ),
    ).toContain("API044");
  });

  test("the registry text is read leniently", () => {
    expect(readPlanned(PLANNED)?.length).toBe(2);
    expect(readPlanned('{"routes": [{}]}')).toEqual([
      { method: "", path: "", feature: "", adr: "", phase: "", status: "" },
    ]);
    expect(readPlanned("{}")).toEqual([]);
    expect(readPlanned("{")).toBeNull();
  });
});

describe("the route lists of this repository", () => {
  const root = findRoot();
  const config = loadApiConfig(root);
  if (!config) throw new Error("harness/config/api-contract.yaml is missing");
  const read = (file: string): string => readFileSync(path.join(root, file), "utf8");

  test("the table of the features agrees with the planned registry and the contract [REQ-1529]", () => {
    expect(checkRoutes(root, config, JSON.parse(read(config.openapi)))).toEqual([]);
  });

  test("the planned registry holds only routes that are not there in any shape [REQ-1528]", () => {
    const routes = readPlanned(read(config.planned)) ?? [];
    expect(routes.length).toBeGreaterThan(0);
    const wrong = [/^\/v1\/jobs(\/|:|$)/, /:release:discard|:approve:reject|:rewrap:retire/];
    expect(routes.filter((r) => wrong.some((pattern) => pattern.test(r.path)))).toEqual([]);
    expect(routes.filter((r) => r.phase === "alpha-1" || r.phase === "alpha-2")).toEqual([]);
  });

  test("every planned route is sorted by a decision, and a known limit says what works now [REQ-1928]", () => {
    const dir = "docs/design-docs/adr";
    const row =
      /^\| `([A-Z]+ [^`]+)` \| (REST로 된다\(다른 경로\)|예외|알려진 한계) \| (.*?) *\|$/gm;
    const sorted = new Map(
      readdirSync(path.join(root, dir))
        .flatMap((name) => [...read(`${dir}/${name}`).matchAll(row)])
        .map((m) => [m[1], { kind: m[2], way: m[3] }]),
    );
    const routes = (readPlanned(read(config.planned)) ?? []).map((r) => `${r.method} ${r.path}`);
    expect(routes.filter((route) => !sorted.get(route)?.way)).toEqual([]);
    const contract = JSON.parse(read(config.openapi)) as { paths: Record<string, object> };
    expect(contract.paths["/v1/definition-sets"]).toHaveProperty("get");
  });
});
