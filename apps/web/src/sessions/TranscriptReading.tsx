import type { Remote } from "@openvandra/keywire/state";
import { decodeTranscriptLoad, LOADING } from "@vandra/app";
import { Progress } from "@/components/ui/progress";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { loadPercent } from "./transcriptLoad.ts";

// TranscriptReading is how far the Node has read a conversation shown
// from what was here before, along its top edge while it reads: what is
// new comes once it has. Past a short wait, so a quick read shows nothing.
export function TranscriptReading({ client, session }: { client: Remote; session: string }) {
  const row = useCollection(client, LOADING)?.find((r) => r.id === session);
  const reading = row ? decodeTranscriptLoad(row.data) : undefined;
  if (!reading || reading.total <= 0n) return null;
  return (
    <Progress
      value={loadPercent(undefined, reading, false)}
      aria-label={t("session.loading")}
      className="pointer-events-none absolute inset-x-0 top-0 z-10 animate-wait-in"
    />
  );
}
