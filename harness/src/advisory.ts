/**
 * Rule codes reported as notices, not failures (ADR-0169). The checks still run and still find them; `finish`
 * prints them as `NOTE` lines and does not fail on them. To make one a failure again, take it out of this list.
 */

/** Every code of these families is a notice. */
const ADVISORY_FAMILIES: readonly string[] = ["COV", "GOCOV", "TRACE"];

/** Single codes that are notices. */
const ADVISORY_CODES: ReadonlySet<string> = new Set([
  "DOC010", // a covered or followed file changed after the last check of the doc
  "DOC011", // a doc never checked
  "DOC013", // a `recheck: release` relation is stale (release check)
  "DOC020", // a doc older than its kind allows
  "DOC050", // a doc too long
  "DOC070", // an accepted ADR's body was edited
  "DOC071", // an accepted ADR is not sealed
  "DOC080", // an ADR without a working enforced_by
  "DOC090", // a new ADR's updates_docs not edited in the same change
  "PROT002", // the ADR that authorizes a protected change is not sealed
]);

export function isAdvisory(code: string): boolean {
  return (
    ADVISORY_CODES.has(code) ||
    ADVISORY_FAMILIES.some((family) => new RegExp(`^${family}\\d{3}$`).test(code))
  );
}
