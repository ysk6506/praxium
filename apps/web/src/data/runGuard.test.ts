import { describe, expect, it } from "vitest";
import type { SyncRunGuardReason } from "../api";
import {
  GUARD_STOP_CODE,
  guardFacts,
  guardReasonName,
  guardStopped,
  guardView,
  guardViews,
  noGuardReason,
} from "./runGuard";

const reason = (patch: Partial<SyncRunGuardReason> = {}): SyncRunGuardReason => ({
  code: "first_apply",
  stop: true,
  type: null,
  closed: null,
  live: null,
  datasets: null,
  left_out: null,
  seen_only: null,
  ...patch,
});

describe("[REQ-779] the reasons the safeguards found are told in easy words", () => {
  it("names a reason as the start form does and shows a code it does not know as it came", () => {
    expect(guardReasonName("first_apply")).toBe("처음 적용");
    expect(guardReasonName("computation_rules_changed")).toBe("계산 규칙이 바뀜");
    expect(guardReasonName("brand_new")).toBe("brand_new");
  });

  it("says a reason that stopped the run stopped it, left the KG as it was, and how a start accepts it", () => {
    for (const code of [
      "first_apply",
      "definitions_changed",
      "computation_rules_changed",
      "incomplete",
      "mass_loss",
    ]) {
      const view = guardView(reason({ code, stop: true }), false);
      expect(view.known).toBe(true);
      expect(view.stop).toBe(true);
      expect(view.effect).toContain("이 이유로 실행이 멈췄습니다");
      expect(view.effect).toContain("KG는 바뀌지 않았습니다");
      expect(view.accept).toContain("‘받아들일 이유’");
      expect(view.accept).toContain(`accept: ${code}`);
      expect(view.found.length).toBeGreaterThan(10);
    }
  });

  it("says in a line what a reason that did not stop the run did instead", () => {
    const words = {
      first_apply: "소스의 모든 레코드로 KG를 계산했습니다",
      definitions_changed: "정의가 바뀌어서 KG 전체를 다시 계산했습니다",
      computation_rules_changed: "계산 규칙이 바뀌어서 KG 전체를 다시 계산했습니다",
      incomplete: "읽지 못한 데이터셋의 객체는 그대로 두고",
      mass_loss: "닫도록 넘겼습니다",
    };
    for (const [code, said] of Object.entries(words)) {
      const view = guardView(reason({ code, stop: false }), false);
      expect(view.stop).toBe(false);
      expect(view.effect).toContain("멈추지 않았습니다");
      expect(view.effect).toContain(said);
    }
  });

  it("says whether the run accepted a reason that did not stop it", () => {
    const accepted = guardView(reason({ code: "mass_loss", stop: false }), true);
    expect(accepted.accepted).toBe(true);
    expect(accepted.accept).toBe("이 실행은 이 이유를 받아들이고 시작했습니다.");
    const letGo = guardView(reason({ code: "definitions_changed", stop: false }), false);
    expect(letGo.accepted).toBe(false);
    expect(letGo.accept).toContain("받아들이지 않아도 됐습니다");
  });

  it("shows a reason it does not know with its code and does not claim it can be accepted", () => {
    const stopped = guardView(reason({ code: "disk_full", stop: true }), false);
    expect(stopped.known).toBe(false);
    expect(stopped.name).toBe("disk_full");
    expect(stopped.found).toContain("‘disk_full’");
    expect(stopped.effect).toBe("이 이유로 실행이 멈췄습니다.");
    expect(stopped.accept).toContain("확인하십시오");
    const letGo = guardView(reason({ code: "disk_full", stop: false }), false);
    expect(letGo.effect).toBe("멈추지 않고 넘어갔습니다.");
  });

  it("tells reasons of one code apart by their type, since mass_loss comes once for each type", () => {
    const a = guardView(reason({ code: "mass_loss", type: "Server" }), false);
    const b = guardView(reason({ code: "mass_loss", type: "Rack" }), false);
    const c = guardView(reason({ code: "first_apply" }), false);
    expect(new Set([a.key, b.key, c.key]).size).toBe(3);
  });
});

describe("[REQ-779] the numbers of a reason are shown where the server gave them", () => {
  it("shows the type, the objects it would close and the objects alive for a mass loss", () => {
    expect(guardFacts(reason({ code: "mass_loss", type: "Server", closed: 12, live: 40 }))).toEqual(
      [
        ["객체 타입", "Server"],
        ["닫으려는 객체", "12개"],
        ["살아 있는 객체", "40개"],
      ],
    );
  });

  it("says the live objects were not counted when the type closes 500 or more, and not known otherwise", () => {
    const many = guardFacts(
      reason({ code: "mass_loss", type: "Server", closed: 1500, live: null }),
    );
    expect(many[2]).toEqual(["살아 있는 객체", "세지 않았습니다(닫으려는 객체가 500개 이상)"]);
    const odd = guardFacts(reason({ code: "mass_loss", type: "Server", closed: 12, live: null }));
    expect(odd[2]).toEqual(["살아 있는 객체", "알 수 없습니다"]);
    const none = guardFacts(reason({ code: "mass_loss", closed: null, live: null }));
    expect(none).toEqual([["살아 있는 객체", "알 수 없습니다"]]);
  });

  it("shows the datasets of an incomplete read, a number the server did not give leaving no line", () => {
    expect(
      guardFacts(reason({ code: "incomplete", datasets: 5, left_out: 2, seen_only: 1 })),
    ).toEqual([
      ["소스의 데이터셋", "5개"],
      ["읽지 못했거나 받지 못한 데이터셋", "2개"],
      ["보인 것만 읽은 데이터셋", "1개"],
    ]);
    expect(guardFacts(reason({ code: "incomplete", datasets: 5 }))).toEqual([
      ["소스의 데이터셋", "5개"],
    ]);
    expect(guardFacts(reason({ code: "incomplete" }))).toEqual([]);
  });

  it("writes counts with separators and shows no numbers for a reason that has none", () => {
    expect(
      guardFacts(reason({ code: "mass_loss", type: "T", closed: 12345, live: 99999 }))[1],
    ).toEqual(["닫으려는 객체", "12,345개"]);
    expect(guardFacts(reason({ code: "first_apply" }))).toEqual([]);
    expect(guardFacts(reason({ code: "definitions_changed" }))).toEqual([]);
  });
});

describe("[REQ-779] the reasons of a run", () => {
  it("reads the reasons of a run in the server's order and marks those the run accepted", () => {
    const views = guardViews({
      guard: [
        reason({ code: "definitions_changed", stop: false }),
        reason({ code: "mass_loss", stop: false, type: "Server", closed: 6, live: 20 }),
      ],
      accept: ["mass_loss"],
    });
    expect(views.map((v) => v.code)).toEqual(["definitions_changed", "mass_loss"]);
    expect(views.map((v) => v.accepted)).toEqual([false, true]);
    expect(guardStopped(views)).toBe(false);
    expect(guardStopped([...views, guardView(reason(), false)])).toBe(true);
  });

  it("gives no reason to a run an older server answered, which has no `guard` and no `accept`", () => {
    expect(guardViews({})).toEqual([]);
    expect(guardViews({ guard: undefined, accept: undefined })).toEqual([]);
    expect(guardStopped([])).toBe(false);
  });

  it("says when there is no reason: none found, not yet judged, or a stop the server gave no reason for", () => {
    expect(noGuardReason({ over: true, stoppedWithout: false })).toBe(
      "안전장치가 찾은 이유가 없습니다.",
    );
    expect(noGuardReason({ over: false, stoppedWithout: false })).toContain(
      "아직 찾은 이유가 없습니다",
    );
    expect(noGuardReason({ over: true, stoppedWithout: true })).toContain("이유를 주지 않았습니다");
    expect(GUARD_STOP_CODE).toBe("ingest_guard_stop");
  });
});
