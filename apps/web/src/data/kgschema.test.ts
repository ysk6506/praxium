import { describe, expect, it } from "vitest";
import { ApiError } from "../api";
import { describeError } from "./errors";

/** A refusal of a read of a KG whose storage does not fit the definitions the server holds (ADR-0152), with the reason given. */
const refusal = (reason?: string): ApiError =>
  new ApiError({
    status: 409,
    code: "conflict.kg_schema_mismatch",
    title: "Conflict",
    params: reason === undefined ? { message: "m" } : { reason, message: "m" },
  });

describe("[REQ-793] a KG that the definitions of the server do not fit is told by its reason", () => {
  it("says what to do next for each reason the reads give", () => {
    const behind = describeError(refusal("generator_behind"));
    expect(behind.kind).toBe("conflict");
    expect(behind.title).toBe("이 KG를 지금 읽을 수 없습니다");
    expect(behind.message).toContain("이전 판");
    expect(behind.hint).toContain("다시 시작");
    expect(describeError(refusal("generator_ahead")).hint).toContain("그 판 이상");
    expect(describeError(refusal("not_additive")).message).toContain("충돌");
  });

  it("keeps the words of the code for a reason it does not know, or none", () => {
    for (const view of [describeError(refusal("follow_pending")), describeError(refusal())]) {
      expect(view.message).toBe("KG의 저장 구조가 서버가 든 정의와 맞지 않습니다.");
      expect(view.hint).toBe("서버 시작 로그에서 이유를 확인하십시오.");
    }
  });
});
