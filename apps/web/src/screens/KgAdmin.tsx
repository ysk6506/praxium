import { useState } from "react";
import {
  attachIssues,
  type ErrorView,
  fieldErrorMessage,
  type KG,
  KG_NAME_RULE,
  useCreateKg,
  useRequestKgDeletion,
} from "../data";
import {
  Button,
  Form,
  Notice,
  ResultNotice,
  Section,
  SelectField,
  SubmitButton,
  TextField,
} from "../ui";

const failure = (error: ErrorView) => ({
  tone: "error" as const,
  title: error.title,
  message: error.message,
  hint: error.hint,
});

/** The words of a KG name the server accepts: a mistake is shown before anything is sent. */
const NAME_HELP = "소문자, 숫자, -, _ 로 1~63자이고 소문자나 숫자로 시작합니다.";

/** Making an empty KG: the name and the role. A KG with the role production must be named main. */
export function NewKgSection(props: { readonly newKey?: () => string }) {
  const [name, setName] = useState("");
  const [role, setRole] = useState("test");
  const [problem, setProblem] = useState<string | undefined>(undefined);
  const make = useCreateKg({ newKey: props.newKey });
  const failed = make.state.status === "error" ? make.state : undefined;
  const attached = attachIssues(failed?.issues ?? [], ["/name", "/role"]);
  const fieldErrors = (pointer: string, own?: string): string[] => [
    ...(own === undefined ? [] : [own]),
    ...(attached.byField.get(pointer) ?? []).map(fieldErrorMessage),
  ];

  async function submit(): Promise<boolean> {
    if (!KG_NAME_RULE.test(name)) {
      setProblem(`KG 이름이 규칙에 맞지 않습니다. ${NAME_HELP}`);
      return false;
    }
    setProblem(undefined);
    const done = await make.submit({ name, role: role as "production" | "test" | "candidate" });
    if (done) setName("");
    return done;
  }

  return (
    <Section title="새 KG" note="빈 KG를 만듭니다. 만든 KG에서 바로 소스를 시험해 볼 수 있습니다.">
      <Form label="새 KG 만들기" onSubmit={submit} className="flex max-w-xl flex-col gap-4">
        <TextField
          label="이름"
          required
          value={name}
          onChange={(event) => {
            setName(event.target.value);
            setProblem(undefined);
          }}
          description={NAME_HELP}
          error={fieldErrors("/name", problem)}
          mono
          spellCheck={false}
        />
        <SelectField
          label="역할"
          value={role}
          onChange={setRole}
          options={[
            { value: "test", label: "테스트" },
            { value: "candidate", label: "후보" },
            { value: "production", label: "운영(이름은 main만)" },
          ]}
          error={fieldErrors("/role")}
        />
        <div className="flex flex-col gap-2">
          <SubmitButton pending={make.isPending} pendingLabel="만드는 중">
            KG 만들기
          </SubmitButton>
          <ResultNotice
            result={
              failed
                ? failure(failed.error)
                : make.state.status === "success"
                  ? { tone: "success", title: "KG를 만들었습니다", message: make.state.result.name }
                  : undefined
            }
          />
        </div>
      </Form>
    </Section>
  );
}

/**
 * The request to delete a KG. A deletion cannot be taken back, so the person types the name of the KG again, and the
 * request still waits for the approvals the server asks for: nothing is deleted by this form alone.
 */
function DeletionForm(props: {
  readonly kg: KG;
  readonly onClose: () => void;
  readonly newKey?: () => string;
}) {
  const { kg, onClose, newKey } = props;
  const [confirm, setConfirm] = useState("");
  const [reason, setReason] = useState("");
  const ask = useRequestKgDeletion({ newKey });
  const failed = ask.state.status === "error" ? ask.state.error : undefined;
  const sent = ask.state.status === "success" ? ask.state.result : undefined;
  const same = confirm === kg.name;

  return (
    <Form
      label={`KG ${kg.name} 지우기 요청`}
      onSubmit={() => (same ? ask.submit({ kg: kg.alias ?? kg.id, confirm, reason }) : false)}
      className="flex max-w-xl flex-col gap-3"
    >
      <Notice tone="warn">
        지우기는 되돌릴 수 없습니다. 요청하면 승인을 기다리고, 요건을 채운 승인이 모이면 KG의 모든
        데이터가 지워집니다. 정의와 소스는 지워지지 않습니다.
      </Notice>
      <TextField
        label={`확인을 위해 KG 이름 ${kg.name}을 다시 입력하십시오`}
        value={confirm}
        onChange={(event) => setConfirm(event.target.value)}
        mono
        spellCheck={false}
      />
      <TextField
        label="이유(선택)"
        value={reason}
        onChange={(event) => setReason(event.target.value)}
      />
      <div className="flex items-center gap-2">
        <SubmitButton pending={ask.isPending} pendingLabel="요청하는 중">
          지우기 요청
        </SubmitButton>
        <Button onClick={onClose}>닫기</Button>
      </div>
      <ResultNotice
        result={
          failed
            ? failure(failed)
            : sent
              ? {
                  tone: "success",
                  title: "지우기를 요청했습니다",
                  message: `요청 ${sent.id}이 승인을 기다립니다.`,
                  hint: "승인은 요청한 사람이 아닌 다른 사람이 합니다.",
                }
              : undefined
        }
      />
    </Form>
  );
}

/** The write side of one row of the KG list: the state of a deletion that was asked, or the way to ask. */
export function KgActions(props: {
  readonly kg: KG;
  readonly admin: boolean;
  readonly newKey?: () => string;
}) {
  const { kg, admin, newKey } = props;
  const [open, setOpen] = useState(false);
  if (kg.deletion) {
    return <span title={kg.deletion.state}>지우기 요청 {kg.deletion.id}</span>;
  }
  if (!admin) return <>—</>;
  if (open) return <DeletionForm kg={kg} onClose={() => setOpen(false)} newKey={newKey} />;
  return (
    <Button variant="danger" onClick={() => setOpen(true)}>
      지우기 요청
    </Button>
  );
}
