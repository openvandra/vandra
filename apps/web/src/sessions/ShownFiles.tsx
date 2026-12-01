import { Cancel01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { createContext, useContext, useSyncExternalStore } from "react";
import {
  Attachment,
  AttachmentAction,
  AttachmentActions,
  AttachmentContent,
  AttachmentDescription,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
} from "@/components/ui/attachment";
import { formatPercent } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { fileSize } from "./attachments.ts";
import type { DownloadState, FileDownloads } from "./fileDownloads.ts";
import { fileGlyph } from "./fileGlyph.ts";
import { saveFile } from "./fileSave.ts";
import type { ShownFile } from "./shownFiles.ts";

// FilesContext downloads the files agents show; absent where none can
// be.
export const FilesContext = createContext<FileDownloads | null>(null);

// ShownFiles are the files an agent showed the user that the conversation
// does not show, each downloaded when pressed.
export function ShownFiles({ files }: { files: ShownFile[] }) {
  return (
    <div className="flex flex-wrap gap-2">
      {files.map((f) => (
        <ShownFileItem key={f.blob} file={f} />
      ))}
    </div>
  );
}

const idle: DownloadState = { state: "idle" };

function ShownFileItem({ file }: { file: ShownFile }) {
  const downloads = useContext(FilesContext);
  const progress = useSyncExternalStore(
    (f) => downloads?.watch(file.blob, f) ?? (() => {}),
    () => downloads?.state(file.blob) ?? idle,
  );
  const start = async () => {
    if (!downloads || downloads.full()) return;
    const sink = await saveFile(file.name);
    if (sink) await downloads.start(file, sink);
  };
  const busy = progress.state === "reading" || progress.state === "preparing";
  const description =
    progress.state === "preparing"
      ? t("file.preparing", {
          percent: formatPercent(
            file.size ? Math.floor((progress.hashed / file.size) * 100) / 100 : 0,
          ),
        })
      : progress.state === "reading"
        ? t("file.progress", { read: fileSize(progress.read), total: fileSize(file.size) })
        : progress.state === "failed"
          ? t(progress.gone ? "file.gone" : "file.failed")
          : fileSize(file.size);
  return (
    <Attachment
      size="sm"
      state={busy ? "processing" : progress.state === "failed" ? "error" : "done"}
    >
      <AttachmentMedia>
        <HugeiconsIcon icon={fileGlyph(file.name, file.mediaType)} strokeWidth={2} />
      </AttachmentMedia>
      <AttachmentContent>
        <AttachmentTitle>{file.name}</AttachmentTitle>
        <AttachmentDescription>{description}</AttachmentDescription>
      </AttachmentContent>
      {downloads && !busy && (
        <AttachmentTrigger
          aria-label={t("file.download", { name: file.name })}
          onClick={() => void start()}
        />
      )}
      {downloads && busy && (
        <AttachmentActions>
          <AttachmentAction
            aria-label={t("file.cancel", { name: file.name })}
            onClick={() => downloads.cancel(file.blob)}
          >
            <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
          </AttachmentAction>
        </AttachmentActions>
      )}
    </Attachment>
  );
}
