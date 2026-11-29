import type { AgentTurnLabels } from "@/components/agent-turn";
import { t } from "../shared/messages.ts";
import { lengthLabels } from "./lengthLabels.ts";

export const turnLabels = {
  steer: t("turn.steer"),
  superseded: t("turn.superseded"),
  cutOffBySteer: t("turn.cutOffBySteer"),
  reconnecting: (attempt, attempts) =>
    attempts === undefined
      ? t("turn.reconnecting", { attempt: String(attempt) })
      : t("turn.reconnectingOf", { attempt: String(attempt), attempts: String(attempts) }),
  offline: t("turn.offline"),
  // A long message sent into the turn folds as the user's others do.
  steerClamp: {
    more: t("markdown.more"),
    less: t("markdown.less"),
    collapse: t("markdown.collapse"),
    ...lengthLabels,
  },
} satisfies Partial<AgentTurnLabels>;
