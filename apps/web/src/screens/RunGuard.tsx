import {
  GUARD_STOP_CODE,
  type GuardView,
  guardStopped,
  guardViews,
  isRunOver,
  noGuardReason,
  routeHash,
  type SyncRun,
} from "../data";
import { Badge, KeyValues, Mono, Section } from "../ui";

function Reason({ view }: { readonly view: GuardView }) {
  return (
    <li className="rounded-md border border-line bg-surface px-3 py-2 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-semibold">{view.name}</span>
        <Badge tone={view.stop ? "warn" : "neutral"}>{view.stop ? "멈춤" : "멈추지 않음"}</Badge>
        <Mono className="text-xs text-muted">{view.code}</Mono>
      </div>
      <p className="mt-1 max-w-prose">{view.found}</p>
      <p className="mt-1 max-w-prose">{view.effect}</p>
      {view.facts.length > 0 ? (
        <div className="mt-2">
          <KeyValues items={view.facts.map(([label, value]) => [label, value])} />
        </div>
      ) : null}
      <p className="mt-2 max-w-prose text-muted">{view.accept}</p>
    </li>
  );
}

/**
 * The reasons the safeguards found before the apply, one by one: what each found, whether it stopped the run, the
 * numbers, and whether a start can accept it. A reason that did not stop the run is told in a line too (the run
 * computed everything, for one).
 */
export function GuardSection({ run }: { readonly run: SyncRun }) {
  const views = guardViews(run);
  const over = isRunOver(run.stage);
  return (
    <Section
      title="안전장치"
      note="KG에 적용하기 전에 안전장치가 찾은 이유입니다. 코드와 숫자만 있고 소스의 값은 들어 있지 않습니다."
    >
      {views.length === 0 ? (
        <p className="text-sm text-muted">
          {noGuardReason({ over, stoppedWithout: run.end?.code === GUARD_STOP_CODE })}
        </p>
      ) : (
        <>
          <ul aria-label="안전장치가 찾은 이유" className="flex flex-col gap-2">
            {views.map((view) => (
              <Reason key={view.key} view={view} />
            ))}
          </ul>
          {guardStopped(views) ? (
            <p className="mt-3 text-sm">
              새 실행은 <a href={routeHash({ page: "runs" })}>수집 실행</a> 화면에서 시작합니다.
            </p>
          ) : null}
        </>
      )}
    </Section>
  );
}
