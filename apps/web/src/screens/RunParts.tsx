import type { ReactNode } from "react";
import { routeHash, stageName, stageTone } from "../data";
import { Badge, Mono } from "../ui";

/** An id or a code in a cell of a table: it stays on one line, and the table scrolls sideways when it must. */
export function CellCode({ children }: { readonly children: ReactNode }) {
  return <Mono className="whitespace-nowrap break-normal">{children}</Mono>;
}

/** The stage of a run in words, in the tone of what it means. The code is in the tooltip. */
export function StageBadge({ stage }: { readonly stage: string }) {
  return (
    <Badge tone={stageTone(stage)} title={stage}>
      {stageName(stage)}
    </Badge>
  );
}

/** A link to one run. */
export function RunLink({ id }: { readonly id: number }) {
  return (
    <a href={routeHash({ page: "run", id })} className="font-medium whitespace-nowrap">
      실행 {id}
    </a>
  );
}
