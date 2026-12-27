import { memo, useState } from "react";
import { MessageOutline, type MessageOutlineLabels } from "@/components/message-outline";
import { MessageReader, type MessageReaderLabels } from "@/components/message-reader";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { Markdown } from "./Markdown.tsx";

// Answer is what the agent said: a long answer with its outline, to read
// on its own too.
export const Answer = memo(function Answer({
  text,
  live,
  source,
}: {
  text: string;
  live: boolean;
  source?: string | undefined;
}) {
  const t = useMessages();
  const [reading, setReading] = useState(false);
  const labels = {
    title: t("answer.outline"),
    previous: t("answer.previous"),
    next: t("answer.next"),
    open: t("answer.open"),
    end: (screens: number) =>
      screens === 1 ? t("answer.endOne") : t("answer.end", { n: screens }),
    position: (section: number, sections: number) => t("answer.position", { section, sections }),
  } satisfies MessageOutlineLabels;
  return (
    <>
      <MessageOutline onOpen={() => setReading(true)} labels={labels}>
        <Markdown text={text} streaming={live} source={source} showPaths />
      </MessageOutline>
      <MessageReader
        open={reading}
        onOpenChange={setReading}
        title={t("answer.title")}
        actions={
          <CopyButton
            value={text}
            labels={{ copy: t("start.copy"), copied: t("turn.copied"), failed: t("copy.failed") }}
          />
        }
        labels={
          {
            ...labels,
            search: t("answer.search"),
            matches: (match, matches) => t("answer.matches", { match, matches }),
            noMatches: t("answer.noMatches"),
            close: t("answer.close"),
            back: t("answer.back"),
            outline: t("answer.outlineButton"),
            previousMatch: t("answer.previousMatch"),
            nextMatch: t("answer.nextMatch"),
          } satisfies MessageReaderLabels
        }
      >
        <Markdown text={text} streaming={false} source={source} showPaths />
      </MessageReader>
    </>
  );
});
