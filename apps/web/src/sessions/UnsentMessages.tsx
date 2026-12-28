import type { SentFile } from "@vandra/app";
import { ComposerQueue } from "@/components/composer-queue";
import type { Unsent } from "../node/keptCommands.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { useImageSources } from "./images.tsx";
import { queueLabels } from "./QueuedMessages.tsx";
import { queuedImages, queueThumbs } from "./queuedAttachments.ts";
import { shownUnsent } from "./unsent.ts";
import { uploadFailure } from "./uploadFailure.ts";

// UnsentMessages shows the messages written to a conversation that wait
// on the reader: kept too long to go without asking, or refused. Each can
// be taken back to edit, sent now or let go.
export function UnsentMessages({
  session,
  machine,
  unsent,
  canEdit = true,
  onSend,
  onRemove,
  onLoad,
}: {
  session: string;
  // machine names where the messages go.
  machine: string;
  unsent: Unsent[];
  // canEdit prevents removing an unsent message into an active queued edit.
  canEdit?: boolean;
  onSend: (id: string) => void;
  onRemove: (id: string) => void;
  onLoad: (text: string, attachments: SentFile[], waiting: Unsent["waiting"]) => void;
}) {
  const masked = useMasking();
  const shown = shownUnsent(unsent, session);
  const srcs = useImageSources(queuedImages(shown.flatMap((u) => u.attachments)));
  if (shown.length === 0) return null;
  return (
    <ComposerQueue
      items={shown.map((u) => ({
        id: u.id,
        text: u.text,
        ...(u.rejected
          ? {
              time: privateText(
                uploadFailure({ code: u.code, message: u.rejected }, machine) ??
                  (u.unanswered ? t("unsent.failed", { name: machine }) : u.rejected),
                masked,
              ),
            }
          : {}),
        attachments: queueThumbs(u.attachments, srcs),
      }))}
      paused
      onSendNow={onSend}
      onRemove={(ids) => {
        for (const id of ids) onRemove(id);
      }}
      {...(canEdit
        ? {
            onEdit: (id: string) => {
              const u = shown.find((x) => x.id === id);
              if (!u) return;
              onRemove(id);
              onLoad(u.text, u.attachments, u.waiting);
            },
          }
        : {})}
      labels={{
        ...queueLabels(),
        paused: t("unsent.title"),
      }}
    />
  );
}
