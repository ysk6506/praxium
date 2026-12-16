/**
 * The routes the server registers equal the contract's paths (rest-api.md 5-2, ADR-0024).
 *
 * API050 the server registers a route the contract does not have, or the other way round
 * API051 the server's routes cannot be listed                      API052 a route needs other roles than the contract says
 * API053 the server marks a route safe or not differently from x-safe of the contract, or safe_posts names an operation the contract does not have
 */
import type { Violation } from "../common";
import { violation } from "../common";
import type { ApiConfig } from "./api-config";
import { asArray, asObject, asString, type JsonObject, operationsOf } from "./api-json";

export interface ServedRoute {
  readonly method: string;
  readonly path: string;
  readonly roles: readonly string[];
  /** Whether the server treats the route as one that changes nothing, so it asks no Idempotency-Key of it (ADR-0241). */
  readonly safe: boolean;
  /** Whether the server asks no Idempotency-Key because the body carries its own id (ADR-0241). */
  readonly ownId?: boolean;
}

/** Runs the routes command and returns what the server registers, or an error text. */
export type RouteLister = () =>
  | { readonly routes: readonly ServedRoute[] }
  | { readonly error: string };

/** Read the output of `praxium api routes --json`. */
export function readServed(text: string): ServedRoute[] | null {
  try {
    const data = asObject(JSON.parse(text) as unknown);
    if (!Array.isArray(data.routes)) return null;
    return asArray(data.routes).map((entry) => {
      const r = asObject(entry);
      return {
        method: asString(r.method),
        path: asString(r.path),
        roles: asArray(r.roles).map(asString),
        safe: r.safe === true,
        ownId: r.own_id === true,
      };
    });
  } catch {
    return null;
  }
}

export function checkServer(config: ApiConfig, doc: JsonObject, list: RouteLister): Violation[] {
  const listed = list();
  if ("error" in listed)
    return [
      violation(
        "API051",
        config.go_root,
        0,
        `the server's routes cannot be listed: ${listed.error}`,
        "Make `go run ./cmd/praxium api routes --json` work in backend/.",
      ),
    ];
  const served = new Map(listed.routes.map((r) => [`${r.method} ${r.path}`, r]));
  const out: Violation[] = [];
  const specified = new Map(operationsOf(doc).map((o) => [`${o.method} ${o.path}`, o]));
  for (const [id, op] of specified) {
    const route = served.get(id);
    if (!route) {
      out.push(
        violation(
          "API050",
          config.openapi,
          0,
          `the contract has ${id} and the server does not register it`,
          "Register the route in the server's route table, or take it out of the contract (and plan it in the registry).",
        ),
      );
      continue;
    }
    const wanted = asArray(op.operation["x-required-role"]).map(asString).sort().join(",");
    if (wanted !== [...route.roles].sort().join(","))
      out.push(
        violation(
          "API052",
          config.openapi,
          0,
          `${id} needs [${[...route.roles].join(", ")}] on the server and [${wanted}] in the contract`,
          "Make x-required-role and the server's route table say the same.",
        ),
      );
    if (op.operation["x-safe"] !== route.safe)
      out.push(
        violation(
          "API053",
          config.openapi,
          0,
          `${id} is x-safe ${String(op.operation["x-safe"])} in the contract and safe ${String(route.safe)} on the server`,
          "Say the same on both sides: list a POST that changes nothing in safe_posts (harness/config/api-contract.yaml) and in the server's safePosts, or in neither.",
        ),
      );
  }
  out.push(...checkOwnId(config, served, specified), ...checkListedNames(config, specified));
  for (const id of served.keys())
    if (!specified.has(id))
      out.push(
        violation(
          "API050",
          config.openapi,
          0,
          `the server registers ${id} and the contract does not have it`,
          "Specify the route in a part of the contract first: the contract comes before the server (rest-api.md 5-1).",
        ),
      );
  return out;
}

/** API053: the own_id_posts list of the contract configuration and the server's ownIDPosts name the same routes (ADR-0241). */
function checkOwnId(
  config: ApiConfig,
  served: ReadonlyMap<string, ServedRoute>,
  specified: ReadonlyMap<string, unknown>,
): Violation[] {
  const out: Violation[] = [];
  for (const [id, route] of served) {
    const listed = (config.own_id_posts ?? []).includes(id);
    const kept = route.ownId === true;
    if (listed !== kept && specified.has(id))
      out.push(
        violation(
          "API053",
          config.openapi,
          0,
          `${id} is ${listed ? "" : "not "}in own_id_posts and ${kept ? "" : "not "}kept once by its own id on the server`,
          "Say the same on both sides: list it in own_id_posts (harness/config/api-contract.yaml) and in the server's ownIDPosts, or in neither.",
        ),
      );
  }
  return out;
}

/** API053: safe_posts and own_id_posts name only operations the contract has. */
function checkListedNames(config: ApiConfig, specified: ReadonlyMap<string, unknown>): Violation[] {
  const names = [...Object.values(config.safe_posts ?? {}).flat(), ...(config.own_id_posts ?? [])];
  return names
    .map((n) => n.trim())
    .filter((id) => !specified.has(id))
    .map((id) =>
      violation(
        "API053",
        config.openapi,
        0,
        `safe_posts or own_id_posts names ${id}, which the contract does not have`,
        "Take the entry out of the list, or put the operation back in the contract.",
      ),
    );
}
