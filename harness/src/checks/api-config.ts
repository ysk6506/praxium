/** The configuration of the API contract checks (harness/config/api-contract.yaml, ADR-0024). */
import { existsSync } from "node:fs";
import path from "node:path";
import { loadYaml } from "../common";

export const API_CONFIG_PATH = "harness/config/api-contract.yaml";

export interface ApiConfig {
  readonly openapi: string;
  readonly parts: string;
  readonly planned: string;
  readonly feature_routes: string;
  readonly adr_dir: string;
  readonly go_root: string;
  readonly program: string;
  readonly assemble_args: readonly string[];
  readonly routes_args: readonly string[];
  readonly schema_keywords_source: string;
  readonly schema_keywords: readonly string[];
  /** The only operations that may need no login (`METHOD /path`); every other one needs a token (ADR-0024). */
  readonly anonymous_operations: readonly string[];
  /**
   * The only POST operations that change nothing (`POST /path`), by why they are safe: a closed question, a check of a draft, a read of a
   * remote source, a preview. x-safe of a POST is derived from this list and is not the operation's own claim (ADR-0241, TD-0018).
   */
  readonly safe_posts: Readonly<Record<string, readonly string[]>>;
  /**
   * POST operations that change state and need no Idempotency-Key, because the body carries its own id and a second send with the same id is
   * kept once (`POST /path`; ADR-0241). They declare no Idempotency-Key header.
   */
  readonly own_id_posts?: readonly string[];
  readonly roles: readonly string[];
  readonly phases: readonly string[];
  readonly singular_segments: readonly string[];
  readonly kg_resources: readonly string[];
  readonly action_verbs: readonly string[];
}

/** The configuration, or null when the repository has no API contract (the checks then do nothing). */
export function loadApiConfig(root: string): ApiConfig | null {
  const file = path.join(root, API_CONFIG_PATH);
  return existsSync(file) ? loadYaml<ApiConfig>(file) : null;
}

/** One route of the contract, of the planned registry or of the server. */
export interface RouteKey {
  readonly method: string;
  readonly path: string;
}

export const routeId = (r: RouteKey): string => `${r.method} ${r.path}`;
