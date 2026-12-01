import type { AgentTurnLabels } from "@/components/agent-turn";
import { getMessageLocale, t } from "../shared/messages.ts";
import { lengthLabels } from "./lengthLabels.ts";

export const turnLabels = () =>
  ({
    working: t("turn.working"),
    worked: (duration) => (duration ? t("turn.workedFor", { duration }) : t("turn.worked")),
    failed: (duration) => (duration ? t("turn.failedAfter", { duration }) : t("turn.failedStatus")),
    stopped: (duration) => (duration ? t("turn.stoppedAfter", { duration }) : t("turn.stopped")),
    thinking: t("draft.thinking"),
    thought: (duration) => (duration ? t("turn.thoughtFor", { duration }) : t("turn.thought")),
    verb: (kind, state) => t(`turn.verb.${kind}.${state}`),
    files: (n) => (n === 1 ? t("turn.oneFile") : t("turn.files", { n })),
    script: t("turn.script"),
    tool: t("turn.tool"),
    steps: (n) => (n === 1 ? t("turn.oneStep") : t("turn.steps", { n })),
    failures: (n) => t("turn.failures", { n }),
    edits: (n) => (n === 1 ? t("turn.oneEdit") : t("turn.edits", { n })),
    exit: (code) => t("turn.exit", { code: String(code) }),
    error: t("turn.failedStatus"),
    waiting: t("turn.waiting"),
    earlierLines: (n) => (n === 1 ? t("turn.earlierLinesOne") : t("turn.earlierLines", { n })),
    allLines: (n) => (n === 1 ? t("turn.allLinesOne") : t("turn.allLines", { n })),
    outputTruncatedStart: t("turn.outputTruncatedStart"),
    outputTruncatedEnd: t("turn.outputTruncatedEnd"),
    noOutput: t("turn.noOutput"),
    loadingOutput: t("turn.loadingOutput"),
    loadingSteps: t("turn.loadingSteps"),
    stepsFailed: t("turn.stepsFailed"),
    retry: t("voice.retry"),
    copy: t("turn.copyCommand"),
    copied: t("turn.copied"),
    expand: t("preview.expand"),
    result: t("turn.result"),
    otherActions: (n) => (n === 1 ? t("turn.otherActionsOne") : t("turn.otherActions", { n })),
    summary: (count, kinds, others) => {
      const phrases = [];
      if (count.read)
        phrases.push(
          count.read === 1 ? t("turn.exploredOne") : t("turn.explored", { n: count.read }),
        );
      else if (count.searched)
        phrases.push(
          count.searched === 1 ? t("turn.searchedOne") : t("turn.searched", { n: count.searched }),
        );
      else if (count.listed) phrases.push(t("turn.listed"));
      if (count.edited)
        phrases.push(
          count.edited === 1 ? t("turn.editedOne") : t("turn.edited", { n: count.edited }),
        );
      if (count.ran)
        phrases.push(count.ran === 1 ? t("turn.ranOne") : t("turn.ran", { n: count.ran }));
      phrases.push(...kinds);
      if (count.other)
        phrases.push(count.other === 1 ? t("turn.usedOne") : t("turn.used", { n: count.other }));
      if (others) phrases.push(others);
      return new Intl.ListFormat(getMessageLocale(), { style: "short" }).format(phrases);
    },
    looked: (count) => {
      const phrases = [];
      if (count.read)
        phrases.push(count.read === 1 ? t("turn.readOne") : t("turn.read", { n: count.read }));
      if (count.searched)
        phrases.push(
          count.searched === 1 ? t("turn.searchedOne") : t("turn.searched", { n: count.searched }),
        );
      if (count.listed)
        phrases.push(
          count.listed === 1
            ? t("turn.listedOneFolder")
            : t("turn.listedFolders", { n: count.listed }),
        );
      return new Intl.ListFormat(getMessageLocale(), { style: "short" }).format(phrases);
    },
    event: {
      monitor: t("turn.monitor"),
      task: t("turn.task"),
      wake: t("turn.wake"),
      failed: t("turn.failedStatus"),
      stopped: t("turn.stopped"),
    },
    steer: t("turn.steer"),
    superseded: t("turn.superseded"),
    cutOffBySteer: t("turn.cutOffBySteer"),
    reconnecting: (attempt, attempts) =>
      attempts === undefined
        ? t("turn.reconnecting", { attempt })
        : t("turn.reconnectingOf", { attempt, attempts }),
    offline: t("turn.offline"),
    // A long message sent into the turn folds as the user's others do.
    steerClamp: {
      more: t("markdown.more"),
      less: t("markdown.less"),
      collapse: t("markdown.collapse"),
      ...lengthLabels,
    },
  }) satisfies Partial<AgentTurnLabels>;
