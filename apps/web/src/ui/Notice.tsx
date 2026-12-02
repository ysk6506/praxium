import type { ReactNode } from "react";
import { cx } from "./cx";

export type NoticeTone = "info" | "warn";

const LOOK: Readonly<Record<NoticeTone, { mark: string; word: string }>> = {
  info: { mark: "text-accent", word: "안내" },
  warn: { mark: "text-warn", word: "주의" },
};

/**
 * A note that stays on the page: something to know before acting, not the answer to an action (that is
 * `ResultNotice`). The tone is said in a word, never by color alone. It is not a live region, so a screen reader reads
 * it where it stands.
 */
export function Notice({
  tone = "info",
  children,
}: {
  readonly tone?: NoticeTone;
  readonly children: ReactNode;
}) {
  const look = LOOK[tone];
  return (
    <p className="max-w-prose rounded-md border border-line bg-surface px-3 py-2 text-sm text-fg forced-colors:border-current">
      <span className={cx("mr-1.5 font-semibold", look.mark)}>{look.word}</span>
      {children}
    </p>
  );
}
