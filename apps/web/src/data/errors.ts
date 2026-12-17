/** Turns what went wrong into words a person can act on. The API sends codes; this is where they become Korean. */
import { ApiError, CLIENT_CODES } from "../api";
import { stageName } from "./runs";

export type ErrorKind =
  | "auth"
  | "permission"
  | "notFound"
  | "network"
  | "input"
  | "conflict"
  | "server"
  | "other";

export interface ErrorView {
  readonly kind: ErrorKind;
  readonly title: string;
  readonly message: string;
  /** What to do next, when there is something to do. */
  readonly hint?: string;
  readonly code?: string;
  readonly status?: number;
  readonly traceId?: string;
  /** What the server said about the cause: the fields of the answer that name the field, the message, the target. */
  readonly params?: Readonly<Record<string, unknown>>;
  readonly fieldErrors?: readonly {
    readonly pointer: string;
    readonly code: string;
    readonly message?: string;
  }[];
  /** For a 412: the version the server holds now, and the fields that changed since the caller read it. */
  readonly currentEtag?: string;
  readonly changedFields?: readonly string[];
}

const BY_CODE: Readonly<Record<string, Pick<ErrorView, "kind" | "title" | "message" | "hint">>> = {
  "auth.token_missing": {
    kind: "auth",
    title: "토큰이 없습니다",
    message: "요청에 토큰이 실리지 않았습니다.",
    hint: "접속 설정에서 접근 토큰을 입력하십시오.",
  },
  "auth.token_invalid": {
    kind: "auth",
    title: "토큰이 올바르지 않습니다",
    message: "서버가 이 토큰을 받아들이지 않았습니다.",
    hint: "접속 설정에서 서버를 시작할 때 지정한 토큰을 다시 입력하십시오.",
  },
  "auth.token_expired": {
    kind: "auth",
    title: "토큰이 만료되었습니다",
    message: "토큰의 유효 기간이 지났습니다.",
    hint: "접속 설정에서 새 토큰을 입력하십시오.",
  },
  "not_found.resource": {
    kind: "notFound",
    title: "찾을 수 없습니다",
    message: "요청한 항목이 없거나 이 토큰으로는 볼 수 없습니다.",
  },
  "permission.role_missing": {
    kind: "permission",
    title: "권한이 없습니다",
    message: "이 토큰의 역할로는 이 데이터를 읽을 수 없습니다.",
    hint: "읽기(read) 역할이 있는 토큰으로 접속하십시오.",
  },
  "invalid_input.cursor_invalid": {
    kind: "input",
    title: "페이지 위치가 올바르지 않습니다",
    message: "다음 페이지를 가리키는 값이 더는 사용할 수 없습니다.",
    hint: "첫 페이지부터 다시 보십시오.",
  },
  "invalid_input.precondition_required": {
    kind: "input",
    title: "바꿀 항목의 버전이 필요합니다",
    message: "이 변경은 읽은 시점의 버전을 함께 보내야 하는데, 서버가 그 버전을 받지 못했습니다.",
    hint: "화면을 다시 읽은 뒤 다시 저장하십시오.",
  },
  "invalid_input.idempotency_key_required": {
    kind: "input",
    title: "요청 번호가 필요합니다",
    message:
      "이 요청은 중복 처리를 막는 요청 번호(Idempotency-Key)가 있어야 하는데 실리지 않았습니다.",
    hint: "화면을 다시 읽은 뒤 다시 저장하십시오. 같은 일이 되풀이되면 화면의 오류로 보고하십시오.",
  },
  "conflict.version_mismatch": {
    kind: "conflict",
    title: "다른 곳에서 먼저 바뀌었습니다",
    message: "내가 읽은 뒤에 이 항목이 바뀌어 저장하지 못했습니다.",
    hint: "최신 내용을 다시 읽고, 내 변경이 그대로 맞는지 확인한 뒤 다시 저장하십시오.",
  },
  "conflict.idempotency_key_reused": {
    kind: "conflict",
    title: "같은 요청 번호로 다른 내용을 보냈습니다",
    message: "이 요청 번호는 다른 내용의 요청에 이미 쓰였습니다.",
    hint: "내용을 확인한 뒤 다시 저장하십시오. 새 요청으로 보냅니다.",
  },
  "conflict.request_in_progress": {
    kind: "conflict",
    title: "같은 요청이 처리 중입니다",
    message: "먼저 보낸 같은 요청을 서버가 아직 처리하고 있습니다.",
    hint: "잠시 뒤 결과를 확인하십시오. 같은 내용을 다시 저장해도 한 번만 처리됩니다.",
  },
  "stale.projection_not_ready": {
    kind: "server",
    title: "아직 읽을 수 없습니다",
    message: "서버가 이 데이터를 아직 준비하지 못했습니다.",
    hint: "잠시 후에 다시 시도하십시오.",
  },
  // The queries that people write (ADR-0186): the stable reason is in params.reason.
  "invalid_input.query_failed": {
    kind: "input",
    title: "질의를 실행하지 못했습니다",
    message: "서버나 데이터베이스가 이 질의를 거절했거나 도중에 멈췄습니다.",
    hint: "자세한 이유는 응답의 reason과 value에 있습니다. WHERE로 좁히거나 필요한 열만 고르고 다시 실행하십시오.",
  },
  // The routes of the runs of the sources (ADR-0135, ADR-0140). They are told in the words of the run screen.
  "invalid_input.accept_invalid": {
    kind: "input",
    title: "받아들일 수 없는 안전장치 이유가 있습니다",
    message: "시작 요청의 '받아들일 이유'에 서버가 모르는 값이 들어 있습니다.",
    hint: "화면을 다시 읽은 뒤에 시작하십시오. 같은 일이 되풀이되면 화면의 오류로 알리십시오.",
  },
  "conflict.ingest_run_open": {
    kind: "conflict",
    title: "이 소스는 이미 실행 중입니다",
    message: "이 소스에 끝나지 않은 실행이 있어서 새로 시작할 수 없습니다.",
    hint: "그 실행이 끝나기를 기다리거나, 필요하면 취소한 뒤에 다시 시작하십시오.",
  },
  "conflict.ingest_config_error": {
    kind: "conflict",
    title: "시작할 수 없습니다",
    message: "정의나 설정 때문에 시작할 수 없습니다.",
    hint: "서버 로그에서 trace_id(추적 ID)로 이유를 볼 수 있습니다. 정의나 시크릿을 고친 뒤에 다시 시작하십시오.",
  },
  // A feature the server does not offer (ADR-0214): params.feature names it, params.flag the flag that turns it on and params.store the store it needs.
  "server.feature_disabled": {
    kind: "server",
    title: "이 서버는 이 기능을 쓰지 않습니다",
    message:
      "이 서버는 이 기능을 켜지 않고 시작되었거나, 서버의 저장소가 이 기능을 지원하지 않습니다.",
    hint: "서버를 다시 시작해야 켤 수 있습니다. 방법은 '서버 운영하기' 안내서의 기능 표에 있습니다.",
  },
  // The definitions a server holds (ADR-0152): a KG whose storage does not fit them is not read. params.reason refines it.
  "conflict.kg_schema_mismatch": {
    kind: "conflict",
    title: "이 KG를 지금 읽을 수 없습니다",
    message: "KG의 저장 구조가 서버가 든 정의와 맞지 않습니다.",
    hint: "서버 시작 로그에서 이유를 확인하십시오.",
  },
  "server.ingest_service_closed": {
    kind: "server",
    title: "서버가 내려가는 중입니다",
    message: "서버가 곧 멈춰서 새 실행을 시작하지 않습니다.",
    hint: "서버가 다시 뜬 뒤에 시작하십시오.",
  },
};

const BY_GROUP: Readonly<Record<string, Pick<ErrorView, "kind" | "title" | "message">>> = {
  auth: {
    kind: "auth",
    title: "인증에 실패했습니다",
    message: "서버가 이 요청의 인증을 거절했습니다.",
  },
  permission: {
    kind: "permission",
    title: "권한이 없습니다",
    message: "이 요청을 할 권한이 없습니다.",
  },
  not_found: { kind: "notFound", title: "찾을 수 없습니다", message: "요청한 항목이 없습니다." },
  invalid_input: {
    kind: "input",
    title: "요청이 올바르지 않습니다",
    message: "서버가 요청의 값을 받아들이지 않았습니다.",
  },
  conflict: {
    kind: "conflict",
    title: "충돌했습니다",
    message: "데이터가 바뀌어 요청을 처리하지 못했습니다.",
  },
  stale: {
    kind: "server",
    title: "데이터가 아직 준비되지 않았습니다",
    message: "요청한 시점의 데이터를 읽을 수 없습니다.",
  },
  rate_limited: {
    kind: "server",
    title: "요청이 너무 많습니다",
    message: "잠시 후에 다시 시도하십시오.",
  },
  server: {
    kind: "server",
    title: "서버에 문제가 있습니다",
    message: "서버가 요청을 처리하지 못했습니다.",
  },
};

/** The text of a param, when the server sent one. */
const textParam = (view: ErrorView, name: string): string | undefined => {
  const value = view.params?.[name];
  return typeof value === "string" && value !== "" ? value : undefined;
};

/** The start of a source refused for its definition, a secret or a setting; a source of files is told on its own. */
function refinedConfigError(view: ErrorView): ErrorView {
  const code = textParam(view, "code");
  if (code === "ingest_source_not_on_server") {
    return {
      ...view,
      title: "파일 소스는 서버에서 실행하지 않습니다",
      message: "이 소스는 파일을 읽는 소스라서 서버가 읽지 않습니다.",
      hint: "명령줄의 praxium ingest run으로 수집하십시오.",
    };
  }
  const trace = view.traceId
    ? `서버 로그에서 trace_id ${view.traceId}로 이유를 볼 수 있습니다.`
    : undefined;
  return {
    ...view,
    message: code ? `정의나 설정 때문에 시작할 수 없습니다(서버의 코드: ${code}).` : view.message,
    hint: trace ? `${trace} 정의나 시크릿을 고친 뒤에 다시 시작하십시오.` : view.hint,
  };
}

/** Why a KG cannot be read with the definitions the server holds, by the reason the server gave (ADR-0149, ADR-0152). */
const SCHEMA_REASONS: Readonly<Record<string, Pick<ErrorView, "message" | "hint">>> = {
  generator_behind: {
    message: "이전 판의 프로그램이 만든 KG이고 아직 이 판에 맞춰지지 않았습니다.",
    hint: "이 판의 서버가 시작할 때 맞춥니다. 서버를 다시 시작하고, 그래도 남으면 서버 시작 로그에서 이유를 확인하십시오.",
  },
  generator_ahead: {
    message: "더 새로운 판의 프로그램이 만든 KG입니다.",
    hint: "그 판 이상의 프로그램으로 서버를 실행하십시오.",
  },
  not_additive: {
    message: "KG의 저장 구조와 서버가 든 모델이 서로 충돌합니다.",
    hint: "KG에 맞는 정의로 서버를 실행하거나, 서버의 정의로 KG를 다시 만드십시오.",
  },
};

/** A run that is not in the stage the action needs: the KG is busy with another run, or the run is already over. */
function refinedStateNotAllowed(view: ErrorView): ErrorView {
  if (textParam(view, "reason") === "kg_busy") {
    return {
      ...view,
      title: "KG가 다른 실행 중입니다",
      message: "같은 KG에 반영하는 다른 실행이 있어 지금은 적용할 수 없습니다.",
      hint: "그 실행이 끝난 뒤에 다시 적용하십시오. 이 실행은 계속 확인을 기다립니다.",
    };
  }
  const stage = textParam(view, "stage");
  return {
    ...view,
    title: "이미 끝난 실행입니다",
    message: stage
      ? `이 실행은 이미 끝났습니다(단계: ${stageName(stage)}). 끝난 실행은 취소할 수 없습니다.`
      : "이 실행은 이미 끝났습니다. 끝난 실행은 취소할 수 없습니다.",
    hint: "화면을 다시 읽어 실행의 지금 상태를 확인하십시오.",
  };
}

/** What the server said about a run that could not start or be cancelled, when it changes what a person should do. */
function refinedRun(view: ErrorView): ErrorView {
  if (view.code === "conflict.kg_schema_mismatch") {
    const reason = SCHEMA_REASONS[textParam(view, "reason") ?? ""];
    return reason ? { ...view, ...reason } : view;
  }
  if (view.code === "conflict.ingest_config_error") return refinedConfigError(view);
  if (view.code === "invalid_input.accept_invalid" && Array.isArray(view.params?.allowed)) {
    return {
      ...view,
      message: `서버가 받는 이유는 ${view.params.allowed.join(", ")}뿐입니다.`,
    };
  }
  if (view.code === "conflict.state_not_allowed" && view.params?.resource === "sync-run") {
    return refinedStateNotAllowed(view);
  }
  return view;
}

/** What the server said, when its reason changes what a person should do. */
function refined(view: ErrorView): ErrorView {
  if (view.code === "server.feature_disabled") return refinedFeature(view);
  if (view.code !== "conflict.idempotency_key_reused") return refinedRun(view);
  switch (view.params?.reason) {
    case "secret_shown_once":
      return {
        ...view,
        title: "결과를 다시 보여 줄 수 없습니다",
        message:
          "이 요청의 결과에는 한 번만 보여 주는 비밀 값이 있어, 같은 요청을 다시 보내도 받을 수 없습니다.",
        hint: "처음 요청의 결과를 놓쳤다면 새로 만드십시오.",
      };
    default:
      return view;
  }
}

/** A feature the server does not offer, in the words of the flag that turns it on (ADR-0214). */
function refinedFeature(view: ErrorView): ErrorView {
  const flag = view.params?.flag;
  if (view.params?.feature === "source_ingestion") {
    return {
      ...view,
      title: "이 서버는 수집을 하지 않습니다",
      message: "이 서버는 -source-ingestion 없이 시작되어 수집을 하지 않습니다.",
    };
  }
  if (typeof flag === "string" && flag !== "") {
    return {
      ...view,
      hint: `서버를 ${flag}와 함께 다시 시작해야 켤 수 있습니다. 방법은 '서버 운영하기' 안내서의 기능 표에 있습니다.`,
    };
  }
  return view;
}

/** The version the server holds now, when it refused a change because the version sent was old (412). */
export function currentEtag(view: ErrorView): string | undefined {
  const sent = view.currentEtag ?? view.params?.current_etag;
  return view.code === "conflict.version_mismatch" && typeof sent === "string" && sent !== ""
    ? sent
    : undefined;
}

/** An error of any kind as something to show. An abort is not an error and never reaches here. */
export function describeError(error: unknown): ErrorView {
  if (!(error instanceof ApiError)) {
    return {
      kind: "other",
      title: "예기치 않은 오류",
      message: error instanceof Error ? error.message : "알 수 없는 오류가 발생했습니다.",
    };
  }
  const base = {
    code: error.code,
    status: error.status,
    traceId: error.traceId,
    params: error.params,
    fieldErrors: error.errors,
    currentEtag: error.currentEtag,
    changedFields: error.changedFields,
  };
  if (error.code === CLIENT_CODES.network) {
    return {
      ...base,
      kind: "network",
      title: "서버에 연결하지 못했습니다",
      message: "API 서버가 응답하지 않습니다.",
      hint: "서버가 실행 중인지, 이 화면을 연 주소가 서버의 주소인지 확인하십시오.",
    };
  }
  if (error.code === CLIENT_CODES.badResponse) {
    return {
      ...base,
      kind: "server",
      title: "응답을 읽을 수 없습니다",
      message: `서버가 API 형식이 아닌 응답을 보냈습니다(HTTP ${error.status}).`,
      hint: "프록시와 서버 설정을 확인하십시오.",
    };
  }
  const known = BY_CODE[error.code];
  if (known) return refined({ ...base, ...known });
  const group = BY_GROUP[error.code.split(".")[0] ?? ""];
  if (group) return refinedRun({ ...base, ...group });
  return { ...base, kind: "other", title: error.title, message: error.code, hint: error.fix };
}

/** Whether the person has to change the token to get past this error. */
export const needsToken = (view: ErrorView): boolean => view.kind === "auth";

/** How the person came in, as far as the words of an error depend on it (`entry.ts` has the full set). */
export type AccessMode = "local" | "direct" | "none";

const NEW_ADDRESS_HINT =
  "서버를 다시 시작하면 접속 링크가 바뀝니다. 터미널에 출력된 새 주소를 여십시오.";

/**
 * An authentication error in the words that fit how the person came in. A local-mode server makes its token
 * itself and the person never typed one, so the way out is the new address the server printed. A typed token is
 * typed again in the settings. Other errors, and the typed token, are left as they are.
 */
export function withAccessMode(view: ErrorView, mode: AccessMode): ErrorView {
  if (view.kind !== "auth" || mode !== "local") return view;
  if (view.code === "auth.token_missing") {
    return {
      ...view,
      message: "요청에 접속 링크의 토큰이 실리지 않았습니다.",
      hint: NEW_ADDRESS_HINT,
    };
  }
  return {
    ...view,
    title: "접속 링크가 더는 맞지 않습니다",
    message: "서버가 이 브라우저에 저장된 토큰을 받아들이지 않았습니다.",
    hint: NEW_ADDRESS_HINT,
  };
}

/** The resources a not-found answer can name, with the Korean noun in the forms the sentences need. */
const RESOURCES: Readonly<Record<string, { object: string; subject: string }>> = {
  kg: { object: "KG를", subject: "KG가" },
  object: { object: "객체를", subject: "객체가" },
  object_type: { object: "객체 타입을", subject: "객체 타입이" },
  link_type: { object: "링크 타입을", subject: "링크 타입이" },
  action_type: { object: "액션 타입을", subject: "액션 타입이" },
  trait: { object: "특성을", subject: "특성이" },
  identifier_scheme: { object: "식별자 체계를", subject: "식별자 체계가" },
  problem: { object: "오류 코드를", subject: "오류 코드가" },
  route: { object: "경로를", subject: "경로가" },
  source: { object: "소스를", subject: "소스가" },
  "sync-run": { object: "실행을", subject: "실행이" },
};

/** What to do next when something was not found; a resource that has none takes the one for a KG's items. */
const NOT_FOUND_HINTS: Readonly<Record<string, string>> = {
  kg: "KG 목록에서 읽을 수 있는 KG를 선택하십시오.",
  source: "수집 실행 화면의 소스 목록에서 소스를 고르십시오.",
  "sync-run": "수집 실행 화면의 실행 목록에서 실행을 고르십시오.",
};

/**
 * What a screen knows about what it asked for, by the resource name the server uses (`kg`, `object`, `object_type`).
 * The server names the resource and, in `params.id`, the value it did not find; the screen's own names are for a
 * server that does not send the value yet.
 */
export type Names = Readonly<Partial<Record<"kg" | "object" | "object_type", string>>>;

/** A not-found error that names what was not found. Other errors are left as they are. */
export function withNames(view: ErrorView, names: Names): ErrorView {
  if (view.kind !== "notFound") return view;
  const resource = typeof view.params?.resource === "string" ? view.params.resource : undefined;
  const known = resource ? RESOURCES[resource] : undefined;
  const sent = view.params?.id;
  const name =
    typeof sent === "string" && sent !== ""
      ? sent
      : resource
        ? names[resource as keyof Names]
        : undefined;
  if (!known || !name) return view;
  return {
    ...view,
    title: `${known.object} 찾을 수 없습니다`,
    message: `‘${name}’라는 ${known.subject} 없거나, 이 토큰으로는 볼 수 없습니다.`,
    hint:
      (resource !== undefined && Object.hasOwn(NOT_FOUND_HINTS, resource)
        ? NOT_FOUND_HINTS[resource]
        : undefined) ?? "주소를 잘못 입력했거나, 다른 KG의 항목은 아닌지 확인하십시오.",
  };
}

const FIELD_KEYS = ["field", "pointer", "parameter"];
const MESSAGE_KEYS = ["message", "detail", "reason"];
const SHOWN_AS_FACT = new Set([...FIELD_KEYS, ...MESSAGE_KEYS]);

const firstText = (params: ErrorView["params"], keys: readonly string[]): string | undefined => {
  for (const key of keys) {
    const value = params?.[key];
    if (typeof value === "string" && value !== "") return value;
  }
  return undefined;
};

/** The cause the server gave, to be read at once: which field was refused and what the server said about it. */
export function errorFacts(view: ErrorView): [label: string, value: string][] {
  const facts: [string, string][] = [];
  const field = firstText(view.params, FIELD_KEYS) ?? view.fieldErrors?.[0]?.pointer;
  if (field) facts.push(["필드", field]);
  const message = firstText(view.params, MESSAGE_KEYS);
  if (message) facts.push(["서버 메시지", message]);
  return facts;
}

const plain = (value: unknown): string =>
  typeof value === "string" ? value : (JSON.stringify(value) ?? String(value));

/** What a person who reports the error needs, folded away on the screen: code, status, trace id, the rest of the answer. */
export function errorDetails(view: ErrorView): [label: string, value: string][] {
  const details: [string, string][] = [];
  if (view.code) details.push(["코드", view.code]);
  if (view.status) details.push(["HTTP 상태", String(view.status)]);
  if (view.traceId) details.push(["추적 ID", view.traceId]);
  for (const [key, value] of Object.entries(view.params ?? {})) {
    if (!SHOWN_AS_FACT.has(key)) details.push([key, plain(value)]);
  }
  for (const problem of view.fieldErrors ?? []) details.push([problem.pointer, problem.code]);
  return details;
}

const FIELD_CODES: Readonly<Record<string, string>> = {
  "invalid_input.field_required": "필수 항목입니다",
  "invalid_input.field_format": "형식이 올바르지 않습니다",
  "invalid_input.field": "값이 올바르지 않습니다",
};

/** The words for a code the server gave for one field (`errors[].code`). A code the table does not know shows as it is. */
export function fieldErrorMessage(code: string): string {
  return FIELD_CODES[code] ?? `값이 올바르지 않습니다(${code})`;
}
