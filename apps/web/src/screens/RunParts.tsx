import { routeHash, stageName, stageTone } from "../data";
import { Badge } from "../ui";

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
    <a href={routeHash({ page: "run", id })} className="font-medium">
      실행 {id}
    </a>
  );
}
