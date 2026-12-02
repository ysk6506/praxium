import { type ReactNode, useState } from "react";
import {
  ACCEPT_REASONS,
  attachIssues,
  DEFAULT_KG,
  describeRunError,
  type ErrorView,
  FIRST_APPLY,
  fieldErrorMessage,
  type IngestSource,
  neverRan,
  openRunOf,
  routeHash,
  type StartPermission,
  type StartProblems,
  sourceLabel,
  startBody,
  startProblems,
  toggleReason,
  useStartRun,
} from "../data";
import {
  Checkbox,
  Form,
  LoadingState,
  Notice,
  ResultNotice,
  Section,
  SelectField,
  SubmitButton,
  TextField,
} from "../ui";

const isText = (value: string | undefined): value is string => value !== undefined && value !== "";

/** What to show of a failed start: the words of the error, and a link to the run that is open when the error names one. */
function startFailure(error: ErrorView) {
  const view = describeRunError(error, "start");
  const open = openRunOf(view);
  return {
    tone: "error" as const,
    title: view.title,
    message: view.message,
    hint:
      open === undefined ? (
        view.hint
      ) : (
        <>
          {view.hint} <a href={routeHash({ page: "run", id: open })}>실행 {open} 보기</a>
        </>
      ),
  };
}

/** The safeguard reasons a start may accept, each with what it means in easy words. */
function AcceptReasons(props: {
  readonly accept: readonly string[];
  readonly onToggle: (code: string, on: boolean) => void;
}) {
  return (
    <fieldset className="flex flex-col gap-1">
      <legend className="text-sm font-medium">받아들일 안전장치 이유</legend>
      <p className="mb-1 max-w-prose text-xs text-muted">
        안전장치는 위험해 보이는 적용을 멈춰요. 이유를 알고 받아들일 때만 체크하세요. 체크하지 않은
        이유로 멈추면 실행은 취소로 끝나요.
      </p>
      {ACCEPT_REASONS.map((reason) => (
        <Checkbox
          key={reason.code}
          checked={props.accept.includes(reason.code)}
          onChange={(on) => props.onToggle(reason.code, on)}
          description={reason.help}
        >
          {reason.name}
        </Checkbox>
      ))}
    </fieldset>
  );
}

function StartRunForm(props: {
  readonly sources: readonly IngestSource[];
  readonly onOpenRun: (id: number) => void;
  readonly newKey?: () => string;
}) {
  const { sources, onOpenRun, newKey } = props;
  const [kg, setKg] = useState(DEFAULT_KG);
  const [sourceId, setSourceId] = useState(sources.length === 1 ? (sources[0]?.id ?? "") : "");
  const [accept, setAccept] = useState<readonly string[]>([]);
  const [problems, setProblems] = useState<StartProblems>({});
  const start = useStartRun({ newKey, onStarted: (run) => onOpenRun(run.id) });
  const source = sources.find((s) => s.id === sourceId);
  const failed = start.state.status === "error" ? start.state : undefined;
  const attached = attachIssues(failed?.issues ?? [], ["/kg", "/source_id"]);

  async function submit(): Promise<boolean> {
    const found = startProblems({ kg, sourceId }, sources);
    setProblems(found);
    if (found.kg !== undefined || found.source !== undefined) return false;
    return start.submit(startBody({ kg, sourceId, accept }));
  }

  const fieldErrors = (pointer: string, own: string | undefined): string[] => [
    ...(isText(own) ? [own] : []),
    ...(attached.byField.get(pointer) ?? []).map(fieldErrorMessage),
  ];

  return (
    <Form label="수집 실행 시작" onSubmit={submit} className="flex max-w-xl flex-col gap-4">
      <TextField
        label="KG"
        required
        value={kg}
        onChange={(event) => {
          setKg(event.target.value);
          setProblems((now) => ({ ...now, kg: undefined }));
        }}
        description="결과를 반영할 KG의 이름이나 별칭이에요. 처음에는 main이에요."
        error={fieldErrors("/kg", problems.kg)}
        mono
        spellCheck={false}
      />
      <SelectField
        label="소스"
        required
        value={sourceId}
        onChange={(value) => {
          setSourceId(value);
          setProblems((now) => ({ ...now, source: undefined }));
        }}
        options={[
          { value: "", label: "소스를 고르세요" },
          ...sources.map((s) => ({ value: s.id, label: sourceLabel(s) })),
        ]}
        error={fieldErrors("/source_id", problems.source)}
      />
      {source !== undefined && neverRan(source) && !accept.includes(FIRST_APPLY) ? (
        <Notice tone="warn">
          이 소스는 아직 실행한 적이 없어요. 새 소스의 첫 실행은 아래에서 ‘처음 적용’을 받아들여야
          KG에 적용돼요. 받아들이지 않으면 안전장치가 멈춰서 실행이 취소로 끝나요.
        </Notice>
      ) : null}
      <AcceptReasons
        accept={accept}
        onToggle={(code, on) => setAccept((now) => toggleReason(now, code, on))}
      />
      <div className="flex flex-col gap-2">
        <SubmitButton pending={start.isPending} pendingLabel="시작하는 중">
          실행 시작
        </SubmitButton>
        <ResultNotice result={failed ? startFailure(failed.error) : undefined} />
      </div>
    </Form>
  );
}

/** Starting a run is for the operator role; the others are told so, and have no form. */
export function StartSection(props: {
  readonly sources: readonly IngestSource[];
  readonly permission: StartPermission;
  readonly onOpenRun: (id: number) => void;
  readonly newKey?: () => string;
}) {
  const { sources, permission, onOpenRun, newKey } = props;
  let body: ReactNode;
  if (permission === "unknown") body = <LoadingState label="권한을 확인하는 중" />;
  else if (permission === "denied") {
    body = (
      <Notice tone="warn">
        수집 실행을 시작하려면 operator 역할이 있어야 해요. operator 역할이 있는 토큰으로
        접속하세요. 역할은 서버 관리자가 정해요.
      </Notice>
    );
  } else if (sources.length === 0) {
    body = (
      <Notice>시작할 소스가 없어요. 위의 소스 목록에 소스가 생기면 여기서 시작할 수 있어요.</Notice>
    );
  } else body = <StartRunForm sources={sources} onOpenRun={onOpenRun} newKey={newKey} />;
  return (
    <Section title="실행 시작" note="소스 하나를 KG 하나에 읽어 들이는 실행을 시작해요.">
      {body}
    </Section>
  );
}
