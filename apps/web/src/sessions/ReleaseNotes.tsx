import { useEffect, useState } from "react";
import { Markdown } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { t } from "../shared/messages.ts";
import { changelog, type NotesClient, releaseNotes, releaseVersion } from "./fetchNotes.ts";
import { markdownProps } from "./markdownProps.ts";

type NotesProps = { version: string; client: NotesClient | undefined };

export function ReleaseNotes({ version, client }: NotesProps) {
  if (!releaseVersion.test(version)) return null;
  return (
    <Dialog>
      <DialogTrigger
        render={<Button variant="link" size="sm" className="h-auto self-start px-0" />}
      >
        {t("update.notes")}
      </DialogTrigger>
      <DialogContent size="wide" closeLabel={t("markdown.close")}>
        <DialogHeader>
          <DialogTitle>
            {t("update.notes")} · {version}
          </DialogTitle>
        </DialogHeader>
        <DialogBody>
          <NotesBody key={version} version={version} client={client} />
        </DialogBody>
      </DialogContent>
    </Dialog>
  );
}

function NotesBody({ version, client }: NotesProps) {
  const [body, setBody] = useState<string | null>();
  useEffect(() => {
    let active = true;
    let timer: number | undefined;
    setBody(undefined);
    async function read() {
      const notes = await releaseNotes(version, client).catch(() => null);
      if (!active) return;
      setBody(notes);
      if (notes === "" && client && timer === undefined)
        timer = window.setTimeout(read, 10 * 60_000);
    }
    void read();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [version, client]);
  if (body === null) return <p role="status">{t("update.notesFailed")}</p>;
  if (body === "" && !client) return <p role="status">{t("update.notesConnect")}</p>;
  if (!body) return <p role="status">{t(body === undefined ? "app.loading" : "update.noNotes")}</p>;
  return (
    <Markdown
      {...markdownProps()}
      mode="static"
      linkSafety={{ enabled: true }}
      components={{ img: () => null }}
    >
      {changelog(body)}
    </Markdown>
  );
}
