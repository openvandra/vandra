import type { Remote } from "@bowl42/keywire/state";
import { decodeTranscriptLoad, LOADING } from "@vandra/app";
import { useRef } from "react";
import { Empty, EmptyContent, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Progress, ProgressLabel, ProgressValue } from "@/components/ui/progress";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { fileSize } from "./attachments.ts";
import { loadPercent } from "./transcriptLoad.ts";

// TranscriptLoading is a conversation whose transcript is not here yet,
// in the middle of where it will show: how far it has come, shown past a
// short wait. arrived is what has come of the entries asked for, when
// known.
export function TranscriptLoading({
  client,
  session,
  arrived,
  label,
}: {
  client: Remote;
  session: string;
  arrived: number | undefined;
  label: string;
}) {
  const row = useCollection(client, LOADING)?.find((r) => r.id === session);
  const reading = row ? decodeTranscriptLoad(row.data) : undefined;
  // The Node's row goes once it has read the transcript.
  const seen = useRef(false);
  const read = seen.current && !reading;
  if (reading) seen.current = true;
  // The Node's reading, then what has arrived, each from none: shown, the
  // bar does not go back.
  const shown = useRef(0);
  shown.current = Math.max(shown.current, loadPercent(arrived, reading, read));
  const size =
    reading && reading.total > 0n
      ? t("session.loadingSize", {
          read: fileSize(Number(reading.read)),
          total: fileSize(Number(reading.total)),
        })
      : "";
  return (
    <Empty className="absolute inset-0 animate-wait-in">
      <EmptyHeader>
        <EmptyTitle>{label}</EmptyTitle>
      </EmptyHeader>
      <EmptyContent>
        <Progress
          value={shown.current}
          aria-label={label}
          className="w-full [&_[data-slot=progress-track]]:h-2"
        >
          <ProgressLabel className="font-normal text-muted-foreground tabular-nums">
            {size}
          </ProgressLabel>
          <ProgressValue />
        </Progress>
      </EmptyContent>
    </Empty>
  );
}
