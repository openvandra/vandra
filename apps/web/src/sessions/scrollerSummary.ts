import { t } from "../shared/messages.ts";

// scrollerSummary says what waits below the conversation, if anything.
export function scrollerSummary(
  queued: number,
  questions: number,
  permissions: number,
): string | undefined {
  const phrases: string[] = [];
  if (queued > 0)
    phrases.push(t(queued === 1 ? "scroller.queuedOne" : "scroller.queued", { n: String(queued) }));
  if (questions > 0)
    phrases.push(
      t(questions === 1 ? "scroller.questionOne" : "scroller.questions", { n: String(questions) }),
    );
  if (permissions > 0)
    phrases.push(
      t(permissions === 1 ? "scroller.permissionOne" : "scroller.permissions", {
        n: String(permissions),
      }),
    );
  return phrases.length
    ? phrases.reduce((before, after) => t("scroller.summary", { before, after }))
    : undefined;
}
