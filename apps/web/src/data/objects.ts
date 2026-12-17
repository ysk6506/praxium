/** Objects: a page of one type, the attributes of each row, one object in full, and its neighbors. */
import { useCallback, useEffect, useState } from "react";
import {
  batchGetObjects,
  createClient,
  type FindItem,
  type GetData,
  getObject,
  listObjectLinks,
  type NeighborGroup,
  type NeighborItem,
  type ObjectRef,
  type QueryMeta,
  type Requester,
  type ResultComplete,
  searchObjects,
} from "../api";
import { useToken } from "./connection";
import { describeError, type ErrorView } from "./errors";
import { type AsyncResult, useAsync } from "./useAsync";

export interface ObjectPage {
  readonly items: readonly FindItem[];
  readonly page: ResultComplete;
}

export function useObjectPage(
  kg: string,
  type: string,
  limit: number,
  cursor: string | undefined,
): AsyncResult<ObjectPage> {
  const load = useCallback(
    async (client: Requester): Promise<ObjectPage> => {
      const answer = await searchObjects(client, {
        path: { kg },
        body: { object_type: type, shape: "items", limit, cursor, include_subtypes: false },
      });
      return { items: answer.data, page: answer.meta.result_complete };
    },
    [kg, type, limit, cursor],
  );
  return useAsync(load);
}

export type RowDetail =
  | { readonly status: "ready"; readonly data: GetData }
  | { readonly status: "error"; readonly error: ErrorView };

/** The failure of a row the server did not give: the object is gone, or the caller may not read it (the two look the same). */
const NOT_GIVEN: ErrorView = {
  kind: "other",
  title: "읽지 못한 객체",
  message: "객체가 없거나 읽을 권한이 없습니다.",
};

/** How many rows one call of batch-get reads: the most the server takes at once. */
export const ROW_BATCH_SIZE = 100;

/**
 * The attributes and identifiers of the rows of a page. The find query lists names only, so the rows are read with
 * `batch-get`, a hundred to a call (one call for a page); the table fills when the call is answered. An object the
 * server does not give (it is gone, or the caller may not read it) is shown as failed.
 */
export function useRowDetails(
  kg: string,
  items: readonly FindItem[],
): ReadonlyMap<string, RowDetail> {
  const token = useToken();
  const [details, setDetails] = useState<ReadonlyMap<string, RowDetail>>(new Map());
  useEffect(() => {
    setDetails(new Map());
    if (items.length === 0) return;
    const controller = new AbortController();
    const client = createClient({ token, signal: controller.signal });
    const put = (entries: ReadonlyMap<string, RowDetail>): void => {
      if (!controller.signal.aborted) setDetails((previous) => new Map([...previous, ...entries]));
    };
    const ids = items.map((item) => item.object_id);
    const chunks: string[][] = [];
    for (let at = 0; at < ids.length; at += ROW_BATCH_SIZE)
      chunks.push(ids.slice(at, at + ROW_BATCH_SIZE));
    void Promise.all(
      chunks.map(async (chunk) => {
        try {
          const answer = await batchGetObjects(client, {
            path: { kg },
            body: { object_ids: chunk, include: ["attributes", "identifiers"] },
          });
          const entries = new Map<string, RowDetail>();
          for (const data of answer.data) {
            const id = data.object.object_id;
            if (chunk.includes(id)) entries.set(id, { status: "ready", data });
          }
          for (const id of chunk) {
            if (!entries.has(id)) entries.set(id, { status: "error", error: NOT_GIVEN });
          }
          put(entries);
        } catch (error) {
          const failed = describeError(error);
          put(new Map(chunk.map((id) => [id, { status: "error", error: failed } as RowDetail])));
        }
      }),
    );
    return () => controller.abort();
  }, [kg, items, token]);
  return details;
}

export interface ObjectDetail {
  readonly data: GetData;
  readonly meta: QueryMeta;
}

export function useObject(kg: string, id: string): AsyncResult<ObjectDetail> {
  const load = useCallback(
    async (client: Requester): Promise<ObjectDetail> => {
      const answer = await getObject(client, {
        path: { kg, object_id: id },
        query: {
          include: "attributes,identifiers,link_counts,evidence,provenance",
          shape: "items",
        },
      });
      return { data: answer.data, meta: answer.meta };
    },
    [kg, id],
  );
  return useAsync(load);
}

/** The links of an object as the screens read them: the rows are the data of the answer, the object and the counts per group are its meta. */
export interface NeighborsView {
  readonly object?: ObjectRef;
  readonly groups: readonly NeighborGroup[];
  readonly items: readonly NeighborItem[];
}

export interface NeighborResult {
  readonly data: NeighborsView;
  readonly page: ResultComplete;
}

export const NEIGHBOR_STEPS = [100, 300, 1000] as const;

export function useNeighbors(kg: string, id: string, limit: number): AsyncResult<NeighborResult> {
  const load = useCallback(
    async (client: Requester): Promise<NeighborResult> => {
      const answer = await listObjectLinks(client, {
        path: { kg, object_id: id },
        query: { shape: "items", limit },
      });
      return {
        data: { object: answer.meta.object, groups: answer.meta.groups ?? [], items: answer.data },
        page: answer.meta.result_complete,
      };
    },
    [kg, id, limit],
  );
  return useAsync(load);
}

export interface NeighborGroupView {
  readonly linkType: string;
  readonly direction: string;
  readonly items: readonly NeighborItem[];
}

/** The neighbor items grouped by link type and direction, in the order the API listed them. */
export function groupNeighbors(data: NeighborsView): NeighborGroupView[] {
  const groups = new Map<string, { linkType: string; direction: string; items: NeighborItem[] }>();
  for (const item of data.items) {
    const key = `${item.link_type}\u0000${item.direction}`;
    const group = groups.get(key) ?? {
      linkType: item.link_type,
      direction: item.direction,
      items: [],
    };
    group.items.push(item);
    groups.set(key, group);
  }
  return [...groups.values()];
}

/** How many links a link type and direction have in all, not only among the ones loaded: the sum of the API's groups. */
export function groupTotals(data: NeighborsView): ReadonlyMap<string, number> {
  const totals = new Map<string, number>();
  for (const group of data.groups) {
    const key = `${group.link_type}\u0000${group.direction}`;
    totals.set(key, (totals.get(key) ?? 0) + group.count);
  }
  return totals;
}

/** The key of a group in `groupTotals`. */
export const groupKey = (linkType: string, direction: string): string =>
  `${linkType}\u0000${direction}`;
