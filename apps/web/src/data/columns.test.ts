import { describe, expect, it } from "vitest";
import type { Property } from "../api";
import { columnCandidates, defaultColumns, orderedColumns } from "./columns";

describe("[REQ-812] a deprecated property is not a default column", () => {
  const prop = (name: string, required = false, status = "active"): Property =>
    ({ name, required, status }) as Property;
  const properties = [
    prop("name", true),
    prop("org.old", true, "deprecated"),
    prop("state", true),
    prop("org.gone", false, "deprecated"),
    prop("model"),
  ];

  it("leaves it out of the first columns, required or not", () => {
    expect(defaultColumns(properties)).toEqual(["state", "model"]);
    expect(defaultColumns(properties, 1)).toEqual(["state"]);
  });

  it("keeps it a column a person can pick, since its values stay readable", () => {
    expect(columnCandidates(properties).map((p) => p.name)).toContain("org.gone");
    expect(orderedColumns(properties).map((p) => p.name)).toEqual([
      "org.old",
      "state",
      "org.gone",
      "model",
    ]);
  });
});
