import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import {
  ArrowLeft01Icon,
  Folder01Icon,
  FolderOffIcon,
  GitBranchIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Command,
  CommandEmpty,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { FieldDescription } from "@/components/ui/field";
import { Kbd } from "@/components/ui/kbd";
import { useDialogFocus } from "../shared/focusOnOpen.ts";
import { t } from "../shared/messages.ts";
import { looksAbsolute } from "./folders.ts";
import { relative } from "./PastSessions.tsx";
import { ProjectFolders } from "./ProjectFolders.tsx";
import { type ProjectRow, visibleProjects } from "./projectsList.ts";
import { useBranches } from "./useBranches.ts";

// branchesFor is how many of the projects shown first have their branch
// looked up.
const branchesFor = 20;

export function ProjectDialog({
  client,
  rows,
  nodeKey,
  project,
  open,
  onOpenChange,
  onPick,
  onNone,
  onOpenPath,
}: {
  client: Remote;
  rows: ProjectRow[];
  nodeKey: string;
  project: string | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onPick: (path: string) => void;
  // onNone, if given, offers to choose no project.
  onNone?: () => void;
  onOpenPath: (path: string) => Promise<CommandOutcome>;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {open && (
        <ProjectDialogBody
          client={client}
          rows={rows}
          nodeKey={nodeKey}
          project={project}
          onPick={onPick}
          {...(onNone ? { onNone } : {})}
          onOpenPath={onOpenPath}
          onClose={() => onOpenChange(false)}
        />
      )}
    </Dialog>
  );
}

function ProjectDialogBody({
  client,
  rows,
  nodeKey,
  project,
  onPick,
  onNone,
  onOpenPath,
  onClose,
}: Omit<Parameters<typeof ProjectDialog>[0], "open" | "onOpenChange"> & { onClose: () => void }) {
  const [text, setText] = useState("");
  const [browse, setBrowse] = useState<string | null>(null);
  const matches = visibleProjects(rows, text, nodeKey, "recent");
  const branches = useBranches(
    client,
    matches.slice(0, branchesFor).map((r) => r.path),
  );
  const dialogFocus = useDialogFocus();
  return (
    <DialogContent
      {...dialogFocus}
      data-slot="project-dialog"
      closeLabel={t("folders.close")}
      aria-describedby={undefined}
      size="wide"
    >
      <DialogHeader>
        <DialogTitle className={browse === null ? undefined : "sr-only"}>
          {t("draft.chooseProjectTitle")}
        </DialogTitle>
        {browse !== null && (
          <Button
            variant="ghost"
            className="self-start"
            onClick={() => {
              if (text.startsWith("~") || looksAbsolute(text)) setText("");
              setBrowse(null);
            }}
          >
            <HugeiconsIcon icon={ArrowLeft01Icon} strokeWidth={2} />
            {t("projects.title")}
          </Button>
        )}
      </DialogHeader>
      {browse === null ? (
        <>
          <Command shouldFilter={false} className="min-h-0 flex-1">
            <CommandInput
              value={text}
              placeholder={t("draft.projectSearch")}
              aria-label={t("draft.projectSearch")}
              onValueChange={(value) => {
                setText(value);
                if (value.startsWith("~") || looksAbsolute(value)) setBrowse(value);
              }}
            />
            <CommandList className="min-h-0 max-h-none flex-1">
              <CommandEmpty>{t("projects.noMatches")}</CommandEmpty>
              {onNone && !text && (
                <CommandItem
                  value=""
                  data-checked={project === null}
                  onSelect={() => {
                    onNone();
                    onClose();
                  }}
                >
                  <HugeiconsIcon
                    icon={FolderOffIcon}
                    strokeWidth={2}
                    className="text-muted-foreground"
                  />
                  <span className="flex-1 font-medium">{t("draft.none")}</span>
                </CommandItem>
              )}
              {matches.map((row) => (
                <CommandItem
                  key={row.id}
                  value={row.path}
                  disabled={!!row.unavailable}
                  data-checked={row.path === project}
                  onSelect={() => {
                    // A project known only from history joins the sidebar once chosen.
                    if (row.listed) onPick(row.path);
                    else
                      void onOpenPath(row.path).then((out) => {
                        if (!out.accepted) onPick(row.path);
                      });
                    onClose();
                  }}
                >
                  <HugeiconsIcon
                    icon={Folder01Icon}
                    strokeWidth={2}
                    className="text-muted-foreground"
                  />
                  <span className="flex min-w-0 flex-1 items-center gap-2">
                    <span className="shrink-0 font-medium">
                      {row.name}
                      {row.hint && (
                        <span className="font-normal text-muted-foreground"> {row.hint}</span>
                      )}
                    </span>
                    <span className="truncate text-muted-foreground text-xs">{row.path}</span>
                  </span>
                  <ProjectBranch branch={branches?.get(row.path)} />
                  <span className="w-24 shrink-0 text-end text-muted-foreground text-xs">
                    {row.active > 0 ? relative(row.active) : ""}
                  </span>
                </CommandItem>
              ))}
            </CommandList>
          </Command>
          <DialogFooter className="items-center sm:justify-between">
            <Button variant="outline" onClick={() => setBrowse(project ?? "")}>
              {t("draft.browseFolders")}
            </Button>
            <FieldDescription className="max-sm:hidden">
              <Kbd>↑↓</Kbd> {t("draft.keysMove")} · <Kbd>↵</Kbd> {t("draft.keysChoose")}
            </FieldDescription>
          </DialogFooter>
        </>
      ) : (
        <ProjectFolders client={client} start={browse} onOpenPath={onOpenPath} onClose={onClose} />
      )}
    </DialogContent>
  );
}

// ProjectBranch is a column of a fixed width, so that rows with no branch
// keep the others' in line.
function ProjectBranch({ branch }: { branch: string | undefined }) {
  return (
    <span className="hidden w-32 shrink-0 items-center gap-1 text-muted-foreground text-xs sm:flex">
      {branch && (
        <>
          <HugeiconsIcon icon={GitBranchIcon} strokeWidth={2} className="size-3 shrink-0" />
          <span className="truncate">{branch}</span>
        </>
      )}
    </span>
  );
}
