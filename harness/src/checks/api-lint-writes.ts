/** Rules of the lint about how a write says it is safe or needs a key (ADR-0241), apart from api-lint-operations.ts to keep both short. */
import { asArray, asObject, asString, deref, type OperationRef } from "./api-json";
import { add, type LintContext } from "./api-lint-context";

/** x-safe of a POST is not the operation's own claim: it is true exactly for the POSTs of the safe_posts list (ADR-0241). */
export function lintSafePost(
  ctx: LintContext,
  op: OperationRef,
  where: string,
  safe: boolean,
): void {
  const listed = Object.values(ctx.config.safe_posts ?? {})
    .flat()
    .includes(`POST ${op.path}`);
  if (safe !== listed)
    add(
      ctx,
      "API017",
      where,
      listed
        ? "x-safe is false and the operation is in safe_posts"
        : "x-safe is true and the operation is not in safe_posts",
      "A POST is safe only when it is listed in safe_posts of harness/config/api-contract.yaml with the reason it changes nothing.",
    );
}

/** The Idempotency-Key header of a creating or acting POST says required: true, because the server refuses the call without it (ADR-0241). */
export function lintKeyRequired(ctx: LintContext, op: OperationRef, where: string): void {
  const key = asArray(op.operation.parameters)
    .map((p) => asObject(deref(ctx.doc, p)))
    .find((p) => asString(p.name).toLowerCase() === "idempotency-key");
  if (key && key.required !== true)
    add(
      ctx,
      "API013",
      where,
      "the Idempotency-Key header of a creating or acting POST is not required",
      "Say required: true: the server refuses the call without the key (ADR-0241).",
    );
}

/** A POST of own_id_posts takes no Idempotency-Key: its body carries the id it is kept once by. Says whether the operation is one of them (ADR-0241). */
export function lintOwnId(
  ctx: LintContext,
  op: OperationRef,
  where: string,
  names: readonly string[],
): boolean {
  if (!(ctx.config.own_id_posts ?? []).includes(`POST ${op.path}`)) return false;
  if (names.includes("idempotency-key"))
    add(
      ctx,
      "API013",
      where,
      "a POST that is kept once by an id of its body declares the Idempotency-Key header",
      "Remove the header: the id of the body (capture_id, event_id) does its work, and the description says it is needed (ADR-0241).",
    );
  return true;
}

/** The Idempotency-Key of a POST: a safe one takes none, one kept once by an id of its body declares none, any other declares it, required (rest-api.md 3-6). */
export function lintPostKey(
  ctx: LintContext,
  op: OperationRef,
  where: string,
  names: readonly string[],
  safe: boolean,
): void {
  if (lintOwnId(ctx, op, where, names)) return;
  if (!safe && !names.includes("idempotency-key"))
    add(
      ctx,
      "API013",
      where,
      "a creating or acting POST needs the Idempotency-Key header",
      "Add the IdempotencyKey parameter (rest-api.md 3-6).",
    );
  if (!safe) lintKeyRequired(ctx, op, where);
  if (safe && names.includes("idempotency-key"))
    add(
      ctx,
      "API013",
      where,
      "a safe POST must not take Idempotency-Key",
      "Remove the header: a closed question can be sent again.",
    );
}
