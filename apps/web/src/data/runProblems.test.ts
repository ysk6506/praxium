import { describe, expect, it } from "vitest";
import { ApiError, type RecordProblem } from "../api";
import { describeError } from "./errors";
import {
  collectProblems,
  describeProblemsError,
  FOLD_LIMITS,
  foldText,
  hasFoldedText,
  newProblems,
  PROBLEM_KIND_PARAM,
  PROBLEM_PAGE_SIZE,
  PROBLEMS_NOTE,
  problemKindName,
  problemKindOptions,
  problemKindParams,
  problemLineKey,
  problemQuery,
  problemsAnnouncement,
  problemsEndNote,
  problemsRunNotes,
  problemsSummary,
  problemsUnreadableReason,
  readProblemKind,
  visibleText,
} from "./runProblems";

const line = (patch: Partial<RecordProblem> = {}): RecordProblem => ({
  dataset: "ds_servers",
  key: "SV-0001",
  field: "name",
  kind: "source_conflict",
  reason: "attribute name lost to another source",
  ...patch,
});

const failure = (
  status: number,
  code: string,
  params: Record<string, unknown> = {},
  kind: string | undefined = undefined,
) =>
  describeProblemsError(
    describeError(new ApiError({ status, code, title: "T", traceId: "tr-1", params })),
    { kg: "main", sourceId: "src_a", kind },
  );

describe("[REQ-779] the kinds of problem are named in easy words", () => {
  it("names the kinds of the server's closed list and shows a kind it does not know as it came", () => {
    const closed = [
      "unreadable_line",
      "duplicate_key",
      "shape_changed",
      "incomplete_capture",
      "invalid_value",
      "missing_identity",
      "value_without_object",
      "source_conflict",
      "identity_conflict",
      "link_target_missing",
      "link_target_ambiguous",
      "cardinality",
      "undeclared_column",
      "cell_error",
      "formula_without_value",
      "context_parent_missing",
      "missing_name",
    ];
    for (const kind of closed) expect(problemKindName(kind)).not.toBe(kind);
    expect(new Set(closed.map(problemKindName)).size).toBe(closed.length);
    expect(problemKindName("brand_new_kind")).toBe("brand_new_kind");
    expect(problemKindName("constructor")).toBe("constructor");
  });
});

describe("[REQ-779] the kinds the filter offers come from the report of the run", () => {
  it("offers a kind with its count, leaves out a kind with none, and adds the counts of a repeated code", () => {
    const options = problemKindOptions(
      [
        { code: "cardinality", count: 0 },
        { code: "duplicate_key", count: 1200 },
        { code: "duplicate_key", count: 3 },
      ],
      undefined,
    );
    expect(options).toEqual([{ code: "duplicate_key", label: "중복된 키 (1,203건)" }]);
  });

  it("lists the kinds the table knows in the server's order, then the others as they came", () => {
    const options = problemKindOptions(
      [
        { code: "zz_new", count: 1 },
        { code: "missing_name", count: 2 },
        { code: "aa_new", count: 4 },
        { code: "source_conflict", count: 5 },
      ],
      undefined,
    );
    expect(options.map((o) => o.code)).toEqual([
      "source_conflict",
      "missing_name",
      "zz_new",
      "aa_new",
    ]);
    expect(options[2]?.label).toBe("zz_new (1건)");
  });

  it("drops a count that is not a number, and keeps the kind a shared link filters by", () => {
    expect(problemKindOptions([{ code: "cell_error", count: Number.NaN }], undefined)).toEqual([]);
    const kept = problemKindOptions([{ code: "cell_error", count: 2 }], "missing_name");
    expect(kept.map((o) => o.code)).toEqual(["cell_error", "missing_name"]);
    expect(kept[1]?.label).toBe("이름이 없음");
    const same = problemKindOptions([{ code: "cell_error", count: 2 }], "cell_error");
    expect(same).toHaveLength(1);
  });
});

describe("[REQ-779] the filter lives in the address", () => {
  it("reads the kind from the address, and nothing from an empty or missing pair", () => {
    expect(readProblemKind(new URLSearchParams(`${PROBLEM_KIND_PARAM}=cell_error`))).toBe(
      "cell_error",
    );
    expect(readProblemKind(new URLSearchParams(`${PROBLEM_KIND_PARAM}=`))).toBeUndefined();
    expect(readProblemKind(new URLSearchParams(`${PROBLEM_KIND_PARAM}=%20`))).toBeUndefined();
    expect(readProblemKind(new URLSearchParams("page=2"))).toBeUndefined();
  });

  it("writes one pair for a kind and no pair for none", () => {
    expect(problemKindParams("cell_error")).toEqual({ [PROBLEM_KIND_PARAM]: "cell_error" });
    expect(problemKindParams(undefined)).toEqual({ [PROBLEM_KIND_PARAM]: undefined });
  });

  it("asks the server for the kind with equals, a page of the set size, and the cursor", () => {
    expect(problemQuery(undefined, { limit: PROBLEM_PAGE_SIZE })).toEqual({
      limit: 50,
      cursor: undefined,
    });
    expect(problemQuery("cell_error", { limit: 50, cursor: "c1" })).toEqual({
      limit: 50,
      cursor: "c1",
      filter: { kind: { equals: "cell_error" } },
    });
    expect(PROBLEM_PAGE_SIZE).toBeLessThanOrEqual(1000);
  });
});

describe("[REQ-779] a page adds only the lines not shown yet", () => {
  it("tells a line by all five fields, so two lines the same in all five are one", () => {
    expect(problemLineKey(line())).toBe(problemLineKey(line()));
    for (const patch of [
      { dataset: "ds_x" },
      { key: "SV-2" },
      { field: "power" },
      { kind: "cell_error" },
      { reason: "other" },
    ]) {
      expect(problemLineKey(line(patch))).not.toBe(problemLineKey(line()));
    }
    // A bar or a quote in a text cannot make two different lines look alike.
    expect(problemLineKey(line({ key: 'a","b' }))).not.toBe(
      problemLineKey(line({ key: "a", field: 'b"' })),
    );
  });

  it("leaves out a line a page repeats and keeps the order the server gave", () => {
    const shown = [line({ key: "A" }), line({ key: "B" })];
    const page = [line({ key: "B" }), line({ key: "C" }), line({ key: "C" }), line({ key: "D" })];
    expect(newProblems(shown, page).map((l) => l.key)).toEqual(["C", "D"]);
    expect(newProblems(shown, [])).toEqual([]);
  });

  it("collects the pages in order without a line twice", () => {
    const pages = [
      [line({ key: "A" }), line({ key: "B" })],
      [line({ key: "B" }), line({ key: "C" })],
      [line({ key: "C" })],
    ];
    expect(collectProblems(pages).map((l) => l.key)).toEqual(["A", "B", "C"]);
    expect(collectProblems([])).toEqual([]);
  });
});

describe("[REQ-779] a text of the source is made safe to show", () => {
  it("writes a line break, a tab and other controls as escapes so they show where they are", () => {
    expect(visibleText("a\nb\tc\rd")).toBe("a\\nb\\tc\\rd");
    expect(visibleText("x\u0000y\u001bz\u007f")).toBe("x\\u0000y\\u001bz\\u007f");
    expect(visibleText("a\u0085b")).toBe("a\\u0085b");
  });

  it("writes the marks that turn text around or hide in it as escapes", () => {
    expect(visibleText("ok‮evil")).toBe("ok\\u202eevil");
    expect(visibleText("a​b⁦c﻿d­e")).toBe("a\\u200bb\\u2066c\\ufeffd\\u00ade");
  });

  it("leaves what a person can read as it is: Korean, markup, emoji", () => {
    expect(visibleText('서버-01 <b>x</b> & "y" 😀')).toBe('서버-01 <b>x</b> & "y" 😀');
    expect(visibleText("")).toBe("");
  });
});

describe("[REQ-779] a long text is folded and opened by the line", () => {
  it("keeps a short text and cuts a long one with a mark that it was cut", () => {
    expect(foldText("abc", 5)).toEqual({ text: "abc", folded: false });
    expect(foldText("abcde", 5)).toEqual({ text: "abcde", folded: false });
    expect(foldText("abcdef", 5)).toEqual({ text: "abcde…", folded: true });
  });

  it("does not split a pair of a surrogate", () => {
    const folded = foldText(`ab${"😀"}cd`, 3);
    expect(folded.folded).toBe(true);
    expect(folded.text).toBe("ab…");
  });

  it("says a line has folded text when any of its fields is longer than its limit once made safe", () => {
    expect(hasFoldedText(line())).toBe(false);
    expect(hasFoldedText(line({ key: "k".repeat(FOLD_LIMITS.key + 1) }))).toBe(true);
    expect(hasFoldedText(line({ reason: "r".repeat(FOLD_LIMITS.reason) }))).toBe(false);
    expect(hasFoldedText(line({ reason: "r".repeat(FOLD_LIMITS.reason + 1) }))).toBe(true);
    // Escapes make the text longer: a key of many line breaks is folded by what is drawn.
    expect(hasFoldedText(line({ key: "\n".repeat(FOLD_LIMITS.key / 2 + 1) }))).toBe(true);
  });
});

describe("[REQ-779] the section says what the list is", () => {
  it("says it is the KG's problems now and not the record of the run", () => {
    expect(PROBLEMS_NOTE).toContain("지금 KG에 남아 있는");
    expect(PROBLEMS_NOTE).toContain("이 실행 때의 기록이 아닙니다");
    expect(PROBLEMS_NOTE).toContain("다른 레코드의 문제는 이전 그대로");
  });

  it("says a run that is not over reads the list again once, and a newer run may have changed it", () => {
    expect(problemsRunNotes({ over: true, newerRun: undefined })).toEqual([]);
    const open = problemsRunNotes({ over: false, newerRun: undefined });
    expect(open).toHaveLength(1);
    expect(open[0]).toContain("한 번 다시 읽습니다");
    const newer = problemsRunNotes({ over: true, newerRun: "R-000012" });
    expect(newer).toHaveLength(1);
    expect(newer[0]).toContain("실행 R-000012");
    expect(newer[0]).toContain("이 실행 뒤에 바뀌었을 수 있습니다");
    expect(problemsRunNotes({ over: false, newerRun: "R-000012" })).toHaveLength(2);
  });

  it("counts what is shown against the whole, with the kind named under a filter", () => {
    expect(problemsSummary({ total: 1234, shown: 50, kind: undefined })).toBe(
      "문제는 전체 1,234건이고, 50건을 보입니다.",
    );
    expect(problemsSummary({ total: 3, shown: 3, kind: "cell_error" })).toBe(
      "‘셀 오류’ 문제는 전체 3건이고, 3건을 보입니다.",
    );
    expect(problemsSummary({ total: null, shown: 7, kind: undefined })).toBe(
      "문제 7건을 보입니다.",
    );
  });

  it("tells a screen reader how many lines more added and how many there are now", () => {
    expect(problemsAnnouncement(50, 100)).toBe("50줄을 더 불러왔습니다. 지금 100줄을 보입니다.");
    expect(problemsAnnouncement(0, 100)).toContain("새로 더해진 줄이 없습니다");
  });

  it("does not call a list whole when the server cut it or it changed while it was read", () => {
    expect(problemsEndNote({ total: 5, shown: 5, truncated: false, reason: null })).toBeUndefined();
    expect(
      problemsEndNote({ total: null, shown: 5, truncated: false, reason: null }),
    ).toBeUndefined();
    expect(problemsEndNote({ total: 5, shown: 4, truncated: false, reason: null })).toContain(
      "읽는 사이에 문제가 바뀌어",
    );
    expect(problemsEndNote({ total: 5, shown: 5, truncated: true, reason: "limit" })).toContain(
      "끝까지 주지 않았습니다(이유: limit)",
    );
    expect(problemsEndNote({ total: 5, shown: 5, truncated: true, reason: null })).toBe(
      "서버가 이 목록을 끝까지 주지 않았습니다.",
    );
  });

  it("says why a run with no KG or no source has no list", () => {
    expect(problemsUnreadableReason({ kg: "main", source_id: "src_a" })).toBeUndefined();
    expect(problemsUnreadableReason({ kg: " ", source_id: "src_a" })).toContain(
      "KG가 적혀 있지 않아",
    );
    expect(problemsUnreadableReason({ kg: "main", source_id: "" })).toContain(
      "소스가 적혀 있지 않아",
    );
  });
});

describe("[REQ-779] an error of the list is told in the words of what was asked", () => {
  it("names the role the list needs, from the answer, and says the runs are not enough", () => {
    const refused = failure(403, "permission.role_missing", { required: ["read"] });
    expect(refused.action).toBe("none");
    expect(refused.view.title).toBe("문제 목록을 볼 권한이 없습니다");
    expect(refused.view.message).toContain("read 역할이 있어야 합니다");
    expect(refused.view.message).toContain("실행을 볼 수 있어도");
    expect(refused.view.hint).toContain("read 역할이 있는 토큰");
  });

  it("names every role the answer lists, and read when it lists none", () => {
    const two = failure(403, "permission.role_missing", { required: ["read", "admin"] });
    expect(two.view.message).toContain("read 또는 admin 역할");
    for (const params of [{}, { required: [] }, { required: "read" }, { required: [3, ""] }]) {
      expect(failure(403, "permission.role_missing", params).view.message).toContain("read 역할");
    }
  });

  it("says a server that has no such route does not give the list, whether it answers 503 or 404", () => {
    const disabled = failure(503, "server.feature_disabled");
    const route = failure(404, "not_found.resource", { resource: "route" });
    const bare = failure(404, "not_found.resource");
    for (const answer of [disabled, route, bare]) {
      expect(answer.action).toBe("none");
      expect(answer.view.title).toBe("이 서버는 문제 목록을 주지 않습니다");
      expect(answer.view.message).toContain("실행의 다른 내용은 그대로");
    }
  });

  it("says a KG that is gone, and a source that is not there, by name", () => {
    const kg = failure(404, "not_found.resource", { resource: "kg" });
    expect(kg.view.title).toBe("KG를 찾을 수 없습니다");
    expect(kg.view.message).toContain("‘main’");
    expect(kg.view.message).toContain("지워졌을 수 있습니다");
    expect(kg.action).toBe("none");
    const source = failure(404, "not_found.resource", { resource: "source" });
    expect(source.view.title).toBe("소스를 찾을 수 없습니다");
    expect(source.view.message).toContain("‘src_a’");
  });

  it("offers to clear the filter when the server does not know the kind in the address", () => {
    const unknown = failure(400, "invalid_input.param_invalid", { param: "filter" }, "no_such");
    expect(unknown.action).toBe("clear-filter");
    expect(unknown.view.message).toContain("‘no_such’");
    // Without a filter the same answer is no cause for clearing one.
    expect(failure(400, "invalid_input.param_invalid").action).toBe("retry");
    // A cursor the server refuses is read again from the start, not mended by the filter.
    expect(failure(400, "invalid_input.cursor_invalid", {}, "cell_error").action).toBe("retry");
  });

  it("writes a kind from the address as text that cannot turn the sentence around", () => {
    const odd = failure(400, "invalid_input.param_invalid", {}, "a‮b");
    expect(odd.view.message).toContain("a\\u202eb");
  });

  it("sends a token that is not accepted to the settings and reads again after any other failure", () => {
    expect(failure(401, "auth.token_invalid").action).toBe("settings");
    expect(failure(500, "server.internal").action).toBe("retry");
    expect(failure(0, "client.network").action).toBe("retry");
    const other = describeProblemsError(describeError(new Error("boom")), {
      kg: "main",
      sourceId: "src_a",
      kind: undefined,
    });
    expect(other.action).toBe("retry");
  });
});
