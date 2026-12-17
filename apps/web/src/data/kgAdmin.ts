/**
 * The writes of the KG list (ADR-0254): making an empty KG and asking to delete one. A deletion is a request that waits for
 * the approvals the server asks for (the grade R3); the screen says so and does not promise that the KG is gone.
 */
import { useCallback } from "react";
import {
  createKG,
  getKG,
  getToken,
  type KG,
  type KGCreateRequest,
  type KGDeletion,
  type Requester,
  requestKGDeletion,
  withEtag,
} from "../api";
import { type RefreshableResult, useAsync } from "./useAsync";
import { type Mutation, useMutation } from "./useMutation";

/** The topic a make or a delete request invalidates: the reads of the KG list read again. */
export const TOPIC_KGS = "kgs";

export interface KgWriteOptions {
  /** Makes the `Idempotency-Key`; tests give a counter. */
  readonly newKey?: () => string;
}

/** The name rule of the server for a KG (the same words as `POST /v1/kgs` checks). */
export const KG_NAME_RULE = /^[a-z0-9][a-z0-9_-]{0,62}$/;

/** Make an empty KG. A success tells the list to read again. */
export function useCreateKg(options: KgWriteOptions = {}): Mutation<KGCreateRequest, KG> {
  return useMutation<KGCreateRequest, KG>({
    run: async (client, body, context) =>
      (await createKG(client, { headers: { "Idempotency-Key": context.idempotencyKey }, body }))
        .data,
    newKey: options.newKey,
    invalidates: [TOPIC_KGS],
  });
}

export interface KgDeletionAsk {
  /** The alias or the id the address names the KG by. */
  readonly kg: string;
  /** The name of the KG typed again: the server refuses a request whose name is another. */
  readonly confirm: string;
  readonly reason: string;
}

/** Ask to delete a KG: the version the person saw is read first and sent back as `If-Match`. */
export function useRequestKgDeletion(
  options: KgWriteOptions = {},
): Mutation<KgDeletionAsk, KGDeletion> {
  return useMutation<KgDeletionAsk, KGDeletion>({
    run: async (client: Requester, ask) => {
      const { etag } = await withEtag(client, (c) => getKG(c, { path: { kg: ask.kg } }));
      const answer = await requestKGDeletion(client, {
        path: { kg: ask.kg },
        query: { confirm: ask.confirm, ...(ask.reason === "" ? {} : { reason: ask.reason }) },
        headers: etag === undefined ? undefined : { "If-Match": etag },
      });
      return answer.data;
    },
    newKey: options.newKey,
    invalidates: [TOPIC_KGS],
  });
}

/** Whether the caller holds the admin role: not known yet, yes, or no (a failed read counts as no). */
export type AdminPermission = "unknown" | "allowed" | "denied";

export function useAdminPermission(): AdminPermission {
  const load = useCallback(async (client: Requester): Promise<readonly string[]> => {
    const answer = await getToken(client, { path: { token_id: "current" } });
    return answer.data.subject?.roles ?? [];
  }, []);
  const { state }: RefreshableResult<readonly string[]> = useAsync(load);
  if (state.status === "error") return "denied";
  if (state.status === "loading" || state.data === undefined) return "unknown";
  return state.data.includes("admin") ? "allowed" : "denied";
}
