import { describe, expect, it } from "vitest";
import { ApiError, serializeQuery } from "../api";
import { describeError, withNames } from "./errors";
import { parseRoute, resolveRoute, routeHash, runRef } from "./router";
import {
  ACCEPT_REASONS,
  acceptedReasons,
  actionAllowed,
  applyModeName,
  applyModeReasonText,
  canStartRuns,
  DEFAULT_KG,
  describeEnd,
  describeRunError,
  ENDED_STAGES,
  endClassName,
  formatDuration,
  hasOpenRun,
  isFileSource,
  isFiltered,
  isRunOver,
  kindName,
  neverRan,
  openRunOf,
  readRunsView,
  runDuration,
  runsQuery,
  runsViewParams,
  sourceLabel,
  stageChangeMessage,
  stageFilterName,
  stageName,
  stageTone,
  startBlock,
  startBody,
  startProblems,
  toggleReason,
  triggerName,
  WORKING_STAGES,
} from "./runs";
import { fallbackTitle } from "./screen";

const problem = (code: string, params: Record<string, unknown> = {}, status = 409) =>
  describeError(new ApiError({ status, code, title: "T", traceId: "tr-abc", params }));

describe("[REQ-736] the address of the run screen", () => {
  it("reads and writes #/runs and #/runs/<id>", () => {
    expect(routeHash({ page: "runs" })).toBe("#/runs");
    expect(routeHash({ page: "run", id: "R-000007" })).toBe("#/runs/R-000007");
    expect(parseRoute("#/runs", true)).toEqual({ page: "runs" });
    expect(parseRoute("#/runs/R-000007", true)).toEqual({ page: "run", id: "R-000007" });
    expect(parseRoute("#/runs/R-000007?x=1", true)).toEqual({ page: "run", id: "R-000007" });
    expect(parseRoute("#/runs", false)).toEqual({ page: "settings" });
  });

  it("takes R- and a number from 1 as a run id and nothing else", () => {
    expect(runRef("R-000012")).toBe("R-000012");
    expect(runRef("R-12")).toBe("R-12");
    for (const bad of [
      "12",
      "R-0",
      "R-000000",
      "R--1",
      "R-1.5",
      "abc",
      "",
      "r-1",
      "R-1234567890123456",
    ]) {
      expect(runRef(bad)).toBeUndefined();
    }
    expect(runRef(undefined)).toBeUndefined();
  });

  it("tells an address that names no run from the screens", () => {
    expect(resolveRoute("#/runs", true)).toEqual({ page: "runs" });
    expect(resolveRoute("#/runs/R-000007", true)).toEqual({ page: "run", id: "R-000007" });
    expect(resolveRoute("#/runs/abc", true)).toEqual({ page: "notFound", path: "/runs/abc" });
    expect(resolveRoute("#/runs/R-000007/more", true)).toMatchObject({ page: "notFound" });
    // The lenient reading falls back to the list of runs for a number that is none.
    expect(parseRoute("#/runs/abc", true)).toEqual({ page: "runs" });
  });

  it("names the screens in the title of the page", () => {
    expect(fallbackTitle({ page: "runs" })).toBe("수집 실행 · 프락시움");
    expect(fallbackTitle({ page: "run", id: "R-000007" })).toBe(
      "실행 R-000007 · 수집 실행 · 프락시움",
    );
  });
});

describe("[REQ-736] the stages of a run", () => {
  it("has a name for each stage and shows an unknown one as it came", () => {
    for (const stage of [...WORKING_STAGES, ...ENDED_STAGES]) {
      expect(stageName(stage)).not.toBe(stage);
    }
    expect(stageName("somewhere_new")).toBe("somewhere_new");
    expect(stageName("constructor")).toBe("constructor");
  });

  it("calls only the four ends over, and an unknown stage not over", () => {
    expect(ENDED_STAGES.every(isRunOver)).toBe(true);
    expect(WORKING_STAGES.some(isRunOver)).toBe(false);
    expect(isRunOver("somewhere_new")).toBe(false);
  });

  it("finds an open run in a page", () => {
    expect(hasOpenRun([])).toBe(false);
    expect(hasOpenRun([{ stage: "succeeded" }, { stage: "failed" }])).toBe(false);
    expect(hasOpenRun([{ stage: "succeeded" }, { stage: "applying" }])).toBe(true);
  });

  it("gives each end its own tone and the work the accent", () => {
    expect(stageTone("succeeded")).toBe("ok");
    expect(stageTone("failed")).toBe("danger");
    expect(stageTone("canceled")).toBe("warn");
    expect(stageTone("discarded")).toBe("neutral");
    expect(stageTone("computing")).toBe("accent");
  });

  it("says what changed when the stage does", () => {
    expect(stageChangeMessage("R-000007", "computing", "applying")).toBe(
      "실행 R-000007의 단계가 바뀌었습니다. 이전: 계산하는 중, 지금: KG에 적용하는 중.",
    );
  });
});

describe("[REQ-736] what the end of a run says and what to do next", () => {
  const ended = (stage: string, end: { class?: string; code?: string } | null) =>
    describeEnd({
      stage,
      end: end === null ? null : { class: end.class ?? null, code: end.code ?? null, reason: null },
    } as Parameters<typeof describeEnd>[0]);

  it("says nothing while the run goes on", () => {
    expect(ended("computing", null)).toBeUndefined();
  });

  it("tells a safeguard stop apart from a cancel and says to pick the reasons to accept", () => {
    const stop = ended("canceled", { code: "ingest_guard_stop" });
    expect(stop?.title).toBe("안전장치가 멈췄습니다");
    expect(stop?.next).toContain("받아들일 이유");
    expect(stop?.next).toContain("처음 적용");
    const cancel = ended("canceled", { code: "ingest_run_canceled" });
    expect(cancel?.title).toBe("취소되었습니다");
    expect(ended("canceled", null)?.title).toBe("취소되었습니다");
  });

  it("says by its class why a run failed and what to do", () => {
    expect(ended("failed", { class: "config" })?.title).toContain("정의나 설정");
    expect(ended("failed", { class: "transient" })?.next).toContain("다시 시작");
    expect(ended("failed", { class: "product" })?.title).toContain("프락시움 안의 문제");
    expect(ended("failed", { class: "other" })?.title).toBe("실패했습니다");
    expect(ended("failed", null)?.title).toBe("실패했습니다");
    expect(ended("failed", { class: "constructor" })?.title).toBe("실패했습니다");
  });

  it("says a run succeeded or was discarded", () => {
    expect(ended("succeeded", { class: null as never })?.tone).toBe("ok");
    expect(ended("discarded", { code: "ingest_run_discarded" })?.tone).toBe("neutral");
  });

  it("writes how long a run took only when it is over", () => {
    expect(formatDuration(400)).toBe("1초 미만");
    expect(formatDuration(-5)).toBe("1초 미만");
    expect(formatDuration(5_000)).toBe("5초");
    expect(formatDuration(185_000)).toBe("3분 5초");
    expect(formatDuration(3 * 3600_000 + 7 * 60_000 + 9_000)).toBe("3시간 7분");
    expect(
      runDuration({ started_at: "2030-01-02T03:04:05Z", ended_at: "2030-01-02T03:06:10Z" }),
    ).toBe("2분 5초");
    expect(runDuration({ started_at: "2030-01-02T03:04:05Z", ended_at: null })).toBeUndefined();
    expect(runDuration({ started_at: "x", ended_at: "y" })).toBeUndefined();
  });
});

describe("[REQ-736] the body of a start and what is checked before it is sent", () => {
  const sources = [
    { id: "src_a", disabled: false, adapter: "http" },
    { id: "src_off", disabled: true, adapter: "http" },
    { id: "src_file", disabled: false, adapter: "file" },
  ];

  it("lists the five reasons of the safeguards, each with its words", () => {
    expect(ACCEPT_REASONS.map((r) => r.code)).toEqual([
      "first_apply",
      "definitions_changed",
      "computation_rules_changed",
      "incomplete",
      "mass_loss",
    ]);
    for (const reason of ACCEPT_REASONS) {
      expect(reason.name).not.toBe("");
      expect(reason.help).not.toBe("");
    }
    expect(ACCEPT_REASONS[0]?.help).toContain("첫 실행");
    expect(ACCEPT_REASONS[2]?.help).toContain("정의는 바뀌지 않았습니다");
  });

  it("puts the chosen reasons in the fixed order whatever order they were chosen in", () => {
    expect(acceptedReasons(["mass_loss", "first_apply", "nonsense"])).toEqual([
      "first_apply",
      "mass_loss",
    ]);
    expect(toggleReason([], "mass_loss", true)).toEqual(["mass_loss"]);
    expect(toggleReason(["mass_loss"], "first_apply", true)).toEqual(["first_apply", "mass_loss"]);
    expect(toggleReason(["first_apply", "mass_loss"], "first_apply", false)).toEqual(["mass_loss"]);
  });

  it("[REQ-449] asks for the apply after the review only when the form says so", () => {
    expect(startBody({ kg: "main", sourceId: "src_a", accept: [], review: true })).toEqual({
      kg: "main",
      source_id: "src_a",
      apply: "after_review",
    });
    expect(startBody({ kg: "main", sourceId: "src_a", accept: [], review: false })).toEqual({
      kg: "main",
      source_id: "src_a",
    });
  });

  it("makes one body of one attempt, with the KG trimmed and no accept when none is chosen", () => {
    expect(startBody({ kg: " main ", sourceId: "src_a", accept: [] })).toEqual({
      kg: "main",
      source_id: "src_a",
    });
    const first = startBody({
      kg: DEFAULT_KG,
      sourceId: "src_a",
      accept: ["mass_loss", "first_apply"],
    });
    const second = startBody({
      kg: DEFAULT_KG,
      sourceId: "src_a",
      accept: ["first_apply", "mass_loss"],
    });
    expect(JSON.stringify(first)).toBe(JSON.stringify(second));
    expect(first).toEqual({ kg: "main", source_id: "src_a", accept: ["first_apply", "mass_loss"] });
  });

  it("asks for the KG and a source that is on, in words", () => {
    expect(startProblems({ kg: "main", sourceId: "src_a" }, sources)).toEqual({});
    expect(startProblems({ kg: "  ", sourceId: "src_a" }, sources).kg).toContain("KG");
    expect(startProblems({ kg: "main", sourceId: "" }, sources).source).toContain("고르십시오");
    expect(startProblems({ kg: "main", sourceId: "src_gone" }, sources).source).toContain(
      "고르십시오",
    );
    expect(startProblems({ kg: "main", sourceId: "src_off" }, sources).source).toContain(
      "꺼진 소스",
    );
  });

  it("does not start a source of files from here and says where to collect it", () => {
    const problems = startProblems({ kg: "main", sourceId: "src_file" }, sources);
    expect(problems.source).toContain("파일 소스는 서버에서 실행하지 않습니다");
    expect(problems.source).toContain("praxium ingest run");
    expect(startBlock({ disabled: false, adapter: "file" })).toBe(problems.source);
    expect(startBlock({ disabled: false, adapter: "http" })).toBeUndefined();
    // A source that is off is told as off, whatever it reads.
    expect(startBlock({ disabled: true, adapter: "file" })).toContain("꺼진 소스");
    expect(isFileSource({ adapter: "file" })).toBe(true);
    expect(isFileSource({ adapter: "postgres" })).toBe(false);
  });

  it("labels a source by its name and id, and says why it cannot be picked", () => {
    const base = { id: "src_a", name: "Inventory", disabled: false, adapter: "http" };
    expect(sourceLabel(base)).toBe("Inventory (src_a)");
    expect(sourceLabel({ ...base, disabled: true })).toContain("꺼짐");
    expect(sourceLabel({ ...base, adapter: "file" })).toBe("Inventory (src_a) · 파일 소스");
    expect(sourceLabel({ ...base, disabled: true, adapter: "file" })).toContain("꺼짐");
  });

  it("names the kind, the trigger, the apply mode and the end class, and shows an unknown value as it came", () => {
    expect(kindName("full")).toBe("전체 읽기");
    expect(kindName("incremental")).toBe("증분 읽기");
    expect(kindName("stream")).toBe("스트림 읽기");
    expect(triggerName("manual")).toBe("직접 시작");
    expect(applyModeName("auto")).toBe("자동 적용");
    expect(applyModeName("after_review")).toBe("확인 뒤 적용");
    expect(endClassName("config")).toBe("설정 문제");
    expect(endClassName("transient")).toBe("일시적 문제");
    expect(endClassName("product")).toBe("프락시움 안의 문제");
    for (const name of [kindName, triggerName, applyModeName, endClassName]) {
      expect(name("somewhere_new")).toBe("somewhere_new");
      expect(name("constructor")).toBe("constructor");
      expect(name("")).toBe("");
    }
  });

  it("[REQ-1859] says why a run waits for review in Korean for the codes it knows and as the server said it for the others", () => {
    const message = "The first run of this source waits for review.";
    expect(applyModeReasonText({ code: "first_run_high_risk", message })).toBe(
      "위험 등급이 높은 정의가 닿는 소스의 첫 실행이라서 사람의 확인을 기다립니다.",
    );
    expect(applyModeReasonText({ code: "schedule_after_review", message })).toContain("일정");
    expect(applyModeReasonText({ code: "somewhere_new", message })).toBe(message);
    expect(applyModeReasonText({ code: "constructor", message })).toBe(message);
  });

  it("knows a source that has not run yet", () => {
    expect(neverRan({ last_run: null })).toBe(true);
    expect(neverRan({ last_run: { id: 1 } })).toBe(false);
  });

  it("lets only the operator role start", () => {
    expect(canStartRuns(["operator"])).toBe(true);
    expect(canStartRuns(["viewer", "operator"])).toBe(true);
    expect(canStartRuns(["admin", "viewer"])).toBe(false);
    expect(canStartRuns([])).toBe(false);
  });

  it("reads an action of a run from allowed_actions", () => {
    const actions = [{ action: "cancel", allowed: true }];
    expect(actionAllowed(actions, "cancel")).toBe(true);
    expect(actionAllowed([{ action: "cancel", allowed: false }], "cancel")).toBe(false);
    expect(actionAllowed(actions, "start")).toBe(false);
    expect(actionAllowed([], "cancel")).toBe(false);
  });
});

describe("[REQ-736] the filter of the list of runs and the address", () => {
  it("reads nothing as every run and keeps what is set", () => {
    expect(readRunsView(new URLSearchParams(""))).toEqual({
      source: undefined,
      kg: undefined,
      stage: "all",
    });
    expect(readRunsView(new URLSearchParams("source=src_a&kg=main&stage=failed"))).toEqual({
      source: "src_a",
      kg: "main",
      stage: "failed",
    });
    expect(readRunsView(new URLSearchParams("stage=bogus&source=")).stage).toBe("all");
    expect(readRunsView(new URLSearchParams("source=")).source).toBeUndefined();
  });

  it("writes a pair only for what is not the default, and reads back what it wrote", () => {
    expect(runsViewParams({ source: undefined, kg: undefined, stage: "all" })).toEqual({
      source: undefined,
      kg: undefined,
      stage: undefined,
    });
    const view = { source: "src_a", kg: "main", stage: "open" } as const;
    const written = runsViewParams(view);
    const pairs = new URLSearchParams(
      Object.entries(written).flatMap(([k, v]) => (v === undefined ? [] : [[k, v]])),
    );
    expect(readRunsView(pairs)).toEqual(view);
  });

  it("asks the list for the source, the KG and the stage the view names", () => {
    expect(runsQuery({ source: undefined, kg: undefined, stage: "all" }, { limit: 25 })).toEqual({
      limit: 25,
      cursor: undefined,
    });
    const query = runsQuery(
      { source: "src_a", kg: "main", stage: "failed" },
      { limit: 50, cursor: "c1" },
    );
    expect(serializeQuery(query)).toBe(
      "limit=50&cursor=c1&filter[kg][equals]=main&filter[source_id][equals]=src_a&filter[stage][equals]=failed",
    );
    const open = runsQuery({ source: undefined, kg: undefined, stage: "open" }, { limit: 25 });
    expect(serializeQuery(open)).toBe(`limit=25&filter[stage][in]=${WORKING_STAGES.join(",")}`);
  });

  it("knows whether a view narrows the list, and names the choices of the stage", () => {
    expect(isFiltered({ source: undefined, kg: undefined, stage: "all" })).toBe(false);
    expect(isFiltered({ source: "s", kg: undefined, stage: "all" })).toBe(true);
    expect(isFiltered({ source: undefined, kg: "main", stage: "all" })).toBe(true);
    expect(isFiltered({ source: undefined, kg: undefined, stage: "open" })).toBe(true);
    expect(stageFilterName("open")).toBe("진행 중");
    expect(stageFilterName("all")).toBe("모든 단계");
  });
});

describe("[REQ-736] the errors of the routes of the runs, in words that say what to do", () => {
  it("tells a run that is open by its id so the screen can link to it", () => {
    const view = problem("conflict.ingest_run_open", { run_id: "R-000012" });
    expect(view.title).toContain("이미 실행 중");
    expect(openRunOf(view)).toBe("R-000012");
    expect(openRunOf(problem("conflict.ingest_run_open"))).toBeUndefined();
    expect(openRunOf(problem("conflict.ingest_run_open", { run_id: 12 }))).toBeUndefined();
    expect(openRunOf(problem("conflict.ingest_run_open", { run_id: "R-000000" }))).toBeUndefined();
    expect(
      openRunOf(problem("conflict.state_not_allowed", { run_id: "R-000012" })),
    ).toBeUndefined();
  });

  it("says a definition or a setting kept the start, and where the reason is", () => {
    const view = problem("conflict.ingest_config_error", { code: "org_property_refused" });
    expect(view.message).toContain("정의나 설정 때문에 시작할 수 없습니다");
    expect(view.message).toContain("org_property_refused");
    expect(view.hint).toContain("trace_id tr-abc");
    const bare = problem("conflict.ingest_config_error");
    expect(bare.message).toBe("정의나 설정 때문에 시작할 수 없습니다.");
    expect(bare.hint).toContain("trace_id");
    const untraced = describeError(
      new ApiError({ status: 409, code: "conflict.ingest_config_error", title: "T" }),
    );
    expect(untraced.hint).toContain("trace_id");
  });

  it("says a source of files is not run by a server, when the server refuses it so", () => {
    const view = problem("conflict.ingest_config_error", { code: "ingest_source_not_on_server" });
    expect(view.title).toBe("파일 소스는 서버에서 실행하지 않습니다");
    expect(view.hint).toContain("praxium ingest run");
    expect(view.message).not.toContain("trace_id");
  });

  it("lists the reasons the server takes when it refuses the accept", () => {
    const view = problem(
      "invalid_input.accept_invalid",
      { allowed: ["first_apply", "mass_loss"] },
      400,
    );
    expect(view.message).toBe("서버가 받는 이유는 first_apply, mass_loss뿐입니다.");
    expect(problem("invalid_input.accept_invalid", {}, 400).message).toContain("모르는 값");
  });

  it("says a server without the ingestion does not collect, and one that closes does not start", () => {
    const off = problem(
      "server.feature_disabled",
      { feature: "source_ingestion", flag: "-source-ingestion" },
      503,
    );
    expect(off.message).toContain("-source-ingestion");
    expect(off.message).toContain("수집을 하지 않습니다");
    expect(problem("server.ingest_service_closed", {}, 503).title).toContain("내려가는 중");
  });

  it("says a run that is over cannot be cancelled and names its stage", () => {
    const view = problem("conflict.state_not_allowed", {
      resource: "sync-run",
      stage: "succeeded",
    });
    expect(view.title).toBe("이미 끝난 실행입니다");
    expect(view.message).toContain("성공");
    const bare = problem("conflict.state_not_allowed", { resource: "sync-run" });
    expect(bare.message).toBe("이 실행은 이미 끝났습니다. 끝난 실행은 취소할 수 없습니다.");
    expect(problem("conflict.state_not_allowed", { resource: "kg" }).title).toBe("충돌했습니다");
  });

  it("says by the action that the operator role is needed", () => {
    const refused = problem("permission.role_missing", {}, 403);
    expect(describeRunError(refused, "start").message).toBe(
      "수집 실행을 시작하려면 operator 역할이 있어야 합니다.",
    );
    expect(describeRunError(refused, "cancel").message).toContain("취소하려면");
    expect(describeRunError(refused, "read")).toBe(refused);
    const other = problem("conflict.ingest_run_open", { run_id: "R-000003" });
    expect(describeRunError(other, "start")).toBe(other);
  });

  it("names a run or a source that is not there and where to look instead", () => {
    const run = withNames(
      problem("not_found.resource", { resource: "sync-run", id: "99" }, 404),
      {},
    );
    expect(run.title).toContain("실행");
    expect(run.message).toContain("99");
    expect(run.hint).toContain("실행 목록");
    const source = withNames(
      problem("not_found.resource", { resource: "source", id: "src_x" }, 404),
      {},
    );
    expect(source.hint).toContain("소스 목록");
    const object = withNames(
      problem("not_found.resource", { resource: "object", id: "o1" }, 404),
      {},
    );
    expect(object.hint).toContain("다른 KG");
  });
});
