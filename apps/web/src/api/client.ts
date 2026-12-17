/** The HTTP client under the generated functions: one `request` that knows the token, the paths and the problem format. */
export type QueryValue =
  | string
  | number
  | boolean
  | null
  | undefined
  | readonly QueryValue[]
  | QueryObject;
export interface QueryObject {
  readonly [key: string]: QueryValue;
}

export interface RequestSpec {
  readonly method: string;
  /** The contract path with `{name}` placeholders, such as `/v1/kgs/{kg}/objects/{object_id}`. */
  readonly path: string;
  readonly pathParams?: Readonly<Record<string, string | number>>;
  readonly query?: QueryObject;
  /** Header parameters of the contract such as `Idempotency-Key` and `If-Match`; one that is `undefined` is not sent. */
  readonly headers?: Readonly<Record<string, string | undefined>>;
  readonly body?: unknown;
  /** Told what the answer carried, once it came. `withEtag` uses it; a caller that does not need it leaves it out. */
  readonly onResponse?: (meta: ResponseMeta) => void;
}

/** What an answer carried beside its body. */
export interface ResponseMeta {
  readonly status: number;
  /** The `ETag` header: the version to send back in `If-Match`. Absent when the answer has none. */
  readonly etag: string | undefined;
}

/** What the generated functions need from a client. */
export interface Requester {
  request<T>(spec: RequestSpec): Promise<T>;
}

export interface ClientOptions {
  /** Where the API is; empty means the origin that served the page. */
  readonly baseUrl?: string;
  /** The bearer token. Absent means the request carries no credentials. */
  readonly token?: string;
  readonly fetch?: typeof fetch;
  readonly signal?: AbortSignal;
}

/** One field of a refused input, as the one error body of the API gives it. */
export interface FieldProblem {
  readonly pointer: string;
  readonly code: string;
  readonly message?: string;
}

/** An error answer of the API (a problem document of RFC 9457 with extension members), or a failure to get an answer at all (status 0). */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  /** The short line for the group of the code (the `title` of the problem document). */
  readonly title: string;
  /** What the server says went wrong, as a sentence (the `detail` of the problem document); absent for a failure that never reached the API. */
  readonly detail: string | undefined;
  /** What to do about it (the `fix` of the error body); absent for a failure that never reached the API. */
  readonly fix: string | undefined;
  readonly traceId: string | undefined;
  readonly params: Readonly<Record<string, unknown>>;
  readonly errors: readonly FieldProblem[];
  /** For a 412: the version the resource has now. */
  readonly currentEtag: string | undefined;
  /** For a 412: the fields that changed since the caller read it; undefined where the server cannot say (it is never an empty list). */
  readonly changedFields: readonly string[] | undefined;

  constructor(init: {
    status: number;
    code: string;
    title: string;
    detail?: string;
    fix?: string;
    traceId?: string;
    params?: Readonly<Record<string, unknown>>;
    errors?: readonly FieldProblem[];
    currentEtag?: string;
    changedFields?: readonly string[];
  }) {
    super(`${init.code}: ${init.title}`);
    this.name = "ApiError";
    this.status = init.status;
    this.code = init.code;
    this.title = init.title;
    this.detail = init.detail;
    this.fix = init.fix;
    this.currentEtag = init.currentEtag;
    this.changedFields = init.changedFields;
    this.traceId = init.traceId;
    this.params = init.params ?? {};
    this.errors = init.errors ?? [];
  }
}

/** Codes of failures that never reached the API's problem format. */
export const CLIENT_CODES = {
  network: "client.network",
  badResponse: "client.bad_response",
} as const;

function pairs(name: string, value: QueryValue): string[] {
  if (value === undefined || value === null) return [];
  if (Array.isArray(value)) {
    const items = value.filter((v) => v !== undefined && v !== null);
    return items.length === 0
      ? []
      : [`${name}=${items.map((v) => encodeURIComponent(String(v))).join(",")}`];
  }
  if (typeof value === "object") {
    return Object.entries(value).flatMap(([key, child]) =>
      pairs(`${name}[${key}]`, child as QueryValue),
    );
  }
  return [`${name}=${encodeURIComponent(String(value))}`];
}

/** The query string (without `?`): arrays join with commas, objects use the deepObject style `filter[a][equals]=x`. */
export function serializeQuery(query: QueryObject | undefined): string {
  if (!query) return "";
  return Object.entries(query)
    .flatMap(([name, value]) => pairs(name, value))
    .join("&");
}

/** The URL of a request: placeholders filled and escaped, the query appended. */
export function buildUrl(baseUrl: string, spec: RequestSpec): string {
  const path = spec.path.replace(/\{([^}]+)\}/g, (_, name: string) => {
    const value = spec.pathParams?.[name];
    return encodeURIComponent(value === undefined ? "" : String(value));
  });
  const query = serializeQuery(spec.query);
  return `${baseUrl.replace(/\/$/, "")}${path}${query === "" ? "" : `?${query}`}`;
}

/** The members of the one error body (a problem document of RFC 9457): a code, a status, a title, a detail and what to do. */
interface ProblemBody {
  readonly code: string;
  readonly status: number;
  readonly title: string;
  readonly detail?: string;
  readonly fix?: string;
  readonly trace_id?: string;
  readonly params?: Readonly<Record<string, unknown>>;
  readonly errors?: readonly FieldProblem[];
  readonly current_etag?: string;
  readonly changed_fields?: readonly string[];
}

function problemOf(value: unknown): ProblemBody | undefined {
  if (typeof value !== "object" || value === null) return undefined;
  const v = value as Record<string, unknown>;
  const ok =
    typeof v.code === "string" && typeof v.title === "string" && typeof v.status === "number";
  return ok ? (value as ProblemBody) : undefined;
}

async function errorOf(response: Response): Promise<ApiError> {
  let body: unknown;
  try {
    body = await response.json();
  } catch {
    body = undefined;
  }
  const problem = problemOf(body);
  if (problem !== undefined) {
    return new ApiError({
      status: problem.status,
      code: problem.code,
      title: problem.title,
      detail: problem.detail,
      fix: problem.fix,
      traceId: problem.trace_id,
      params: problem.params,
      errors: problem.errors,
      currentEtag: problem.current_etag,
      changedFields: problem.changed_fields,
    });
  }
  return new ApiError({
    status: response.status,
    code: CLIENT_CODES.badResponse,
    title: response.statusText || `HTTP ${response.status}`,
  });
}

/**
 * The headers a request sends: the contract's header parameters first, then the ones the client owns. Names compare
 * without regard to case, so a caller cannot replace `Authorization`, `Accept` or `Content-Type`.
 */
export function requestHeaders(
  spec: RequestSpec,
  token: string | undefined,
): Record<string, string> {
  const headers: Record<string, string> = {};
  for (const [name, value] of Object.entries(spec.headers ?? {})) {
    if (value !== undefined && value !== "") headers[name] = value;
  }
  for (const name of Object.keys(headers)) {
    if (/^(accept|authorization|content-type)$/i.test(name)) delete headers[name];
  }
  headers.Accept = "application/json";
  if (token) headers.Authorization = `Bearer ${token}`;
  if (spec.body !== undefined) headers["Content-Type"] = "application/json";
  return headers;
}

/** A client over `fetch`. The token goes in the `Authorization` header of every request and nowhere else. */
export function createClient(options: ClientOptions = {}): Requester {
  const doFetch = options.fetch ?? ((input, init) => fetch(input, init));
  return {
    async request<T>(spec: RequestSpec): Promise<T> {
      const headers = requestHeaders(spec, options.token);
      let response: Response;
      try {
        response = await doFetch(buildUrl(options.baseUrl ?? "", spec), {
          method: spec.method,
          headers,
          body: spec.body === undefined ? undefined : JSON.stringify(spec.body),
          signal: options.signal,
        });
      } catch (cause) {
        if (cause instanceof DOMException && cause.name === "AbortError") throw cause;
        throw new ApiError({
          status: 0,
          code: CLIENT_CODES.network,
          title: "The API could not be reached.",
        });
      }
      spec.onResponse?.({
        status: response.status,
        etag: response.headers.get("ETag") ?? undefined,
      });
      if (response.status === 204 || response.status === 304) return undefined as T;
      if (!response.ok) throw await errorOf(response);
      try {
        return (await response.json()) as T;
      } catch {
        throw new ApiError({
          status: response.status,
          code: CLIENT_CODES.badResponse,
          title: "The answer is not JSON.",
        });
      }
    },
  };
}

/**
 * Make a call and also get the `ETag` of its answer. The generated functions return the body only, so a caller that
 * needs the version (to send it back as `If-Match`) wraps the call:
 * `const { data, etag } = await withEtag(client, (c) => getKG(c, { path: { kg } }))`.
 * The wrapper puts a listener on every request the call makes; the `ETag` is that of the last answer.
 */
export async function withEtag<T>(
  client: Requester,
  call: (client: Requester) => Promise<T>,
): Promise<{ readonly data: T; readonly etag: string | undefined }> {
  let etag: string | undefined;
  const listening: Requester = {
    request: <R>(spec: RequestSpec): Promise<R> =>
      client.request<R>({
        ...spec,
        onResponse: (meta) => {
          etag = meta.etag;
          spec.onResponse?.(meta);
        },
      }),
  };
  const data = await call(listening);
  return { data, etag };
}
