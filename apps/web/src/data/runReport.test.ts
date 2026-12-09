import { describe, expect, it } from "vitest";
import type { SyncRunReport } from "../api";
import {
  coverageName,
  DATASET_COLUMNS,
  datasetRows,
  hasReported,
  reportGroups,
  tallyRows,
  warningName,
} from "./runReport";

const report = (patch: Partial<SyncRunReport> = {}): SyncRunReport => ({
  at: "2030-01-02T03:06:09.5Z",
  coverage: { complete: 1, seen_only: 0, incomplete: 0 },
  datasets: [
    {
      dataset: "ds_servers",
      pages: 1,
      records: 120,
      unreadable: 2,
      skipped: 3,
      coverage: "complete",
      added: 100,
      modified: 5,
      unchanged: 10,
      deleted: 1,
      unseen: 4,
      returned: 6,
      duplicates: 7,
      released: 8,
    },
  ],
  identify: {
    bound: 0,
    new_objects: 120,
    new_keys: 120,
    dropped: 0,
    unresolved: 0,
    lost_claims: 0,
    left: 0,
    unsettled: 0,
  },
  expand: { everything: 120, old_objects: 0, expand_retiring_new: 0 },
  recompute: {
    objects: 120,
    recompute_retiring_all: 0,
    empty: 0,
    left: 0,
    too_many: 0,
    unreadable: 0,
    isolated: 0,
    multi_source_attributes: 0,
    decided_by_source_id: 0,
  },
  links: { links: 3, missing: 0, ambiguous: 0, conflicts: 0, lost: 0 },
  isolate: { idents: 0, missing: 0, retiring: 0, cardinality: 0 },
  diff: {
    rows: 123,
    chunks: 1,
    fingerprint: "0123456789ab",
    retired_objects: 0,
    tally: [
      { kind: "object", type: "Server", change: "added", rows: 120 },
      { kind: "link", type: "HostedOn", change: "changed", rows: 3 },
      { kind: "future", type: "T", change: "later", rows: 1 },
    ],
  },
  problems: [],
  other_sources: [],
  warnings: [],
  ...patch,
});

describe("[REQ-736] the report of a run in words", () => {
  it("gives a group for each step with the numbers of the report", () => {
    const groups = reportGroups(report());
    expect(groups.map((g) => g.id)).toEqual([
      "coverage",
      "identify",
      "expand",
      "recompute",
      "links",
      "isolate",
      "diff",
    ]);
    const identify = groups.find((g) => g.id === "identify");
    expect(identify?.rows.find((r) => r.key === "new_objects")).toEqual({
      key: "new_objects",
      label: "새 객체",
      value: 120,
    });
    expect(groups.find((g) => g.id === "diff")?.rows.map((r) => r.value)).toEqual([123, 1, 0]);
    expect(groups.find((g) => g.id === "links")?.rows[0]?.value).toBe(3);
  });

  it("shows a number the report does not carry as 0", () => {
    const thin = report({ links: {} as SyncRunReport["links"] });
    expect(
      reportGroups(thin)
        .find((g) => g.id === "links")
        ?.rows.every((r) => r.value === 0),
    ).toBe(true);
  });

  it("gives a row for each dataset with its numbers in the order of the columns", () => {
    const [row] = datasetRows(report());
    expect(row?.dataset).toBe("ds_servers");
    expect(row?.coverage).toBe("끝까지 읽음");
    expect(row?.counts).toHaveLength(DATASET_COLUMNS.length);
    expect(row?.counts[DATASET_COLUMNS.findIndex(([key]) => key === "added")]).toBe(100);
    expect(row?.counts[DATASET_COLUMNS.findIndex(([key]) => key === "released")]).toBe(8);
    expect(datasetRows(report({ datasets: [] }))).toEqual([]);
  });

  it("names how much of a dataset was read and keeps a value it does not know", () => {
    expect(coverageName("complete")).toBe("끝까지 읽음");
    expect(coverageName("seen_only")).toBe("보인 것만");
    expect(coverageName("incomplete")).toBe("불완전");
    expect(coverageName("later")).toBe("later");
    expect(coverageName("constructor")).toBe("constructor");
  });

  it("names the kind and the change of each line of the difference", () => {
    const rows = tallyRows(report());
    expect(rows[0]).toMatchObject({ kindName: "객체", changeName: "추가", rows: 120 });
    expect(rows[1]).toMatchObject({ kindName: "링크", changeName: "변경" });
    expect(rows[2]).toMatchObject({ kindName: "future", changeName: "later" });
  });

  it("says in words the warnings it knows and shows the others as codes", () => {
    expect(warningName("identify_unsettled")).toContain("정하지 못한");
    expect(warningName("identify_left")).toContain("계획이 없는");
    expect(warningName("recompute_left")).toContain("계산하지 않고");
    expect(warningName("something_new")).toBe("something_new");
  });

  it("knows whether the run has reported yet", () => {
    expect(hasReported(report())).toBe(true);
    expect(hasReported(report({ at: "" }))).toBe(false);
  });
});
