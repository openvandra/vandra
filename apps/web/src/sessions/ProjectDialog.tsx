import { GitBranchIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { useState } from "react";
import { ProjectPicker } from "@/components/agent-app/project-picker";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useDialogFocus } from "../shared/focusOnOpen.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { relative } from "./PastSessions.tsx";
import { ProjectFolders } from "./ProjectFolders.tsx";
import { type ProjectRow, visibleProjects } from "./projectsList.ts";
import { useBranches } from "./useBranches.ts";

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
  const [pickerOpen, setPickerOpen] = useState(true);
  const [text, setText] = useState("");
  const [browse, setBrowse] = useState<string | null>(null);
  const matches = visibleProjects(rows, text, nodeKey, "recent");
  const branches = useBranches(
    client,
    matches.slice(0, 20).map((row) => row.path),
  );
  const selected = rows.find((row) => row.node.key === nodeKey && row.path === project);
  const dialogFocus = useDialogFocus();
  const masked = useMasking();
  return (
    <>
      {browse === null && (
        <DialogContent
          {...dialogFocus}
          size="wide"
          data-slot="project-dialog"
          closeLabel={t("folders.close")}
          aria-describedby={undefined}
        >
          <DialogHeader>
            <DialogTitle>{t("draft.chooseProjectTitle")}</DialogTitle>
          </DialogHeader>
          <ProjectPicker
            variant="outline"
            open={pickerOpen}
            onOpenChange={setPickerOpen}
            none={onNone !== undefined}
            projects={matches.map((row) => pickerProject(row, masked, branches?.get(row.path)))}
            selected={
              selected ? pickerProject(selected, masked, branches?.get(selected.path)) : undefined
            }
            value={selected?.id ?? null}
            onQueryChange={setText}
            onValueChange={(id) => {
              if (id === null) {
                if (onNone) {
                  onNone();
                  onClose();
                }
                return;
              }
              const row = rows.find((row) => row.id === id)!;
              // A project known only from history joins the sidebar once chosen.
              if (row.listed) onPick(row.path);
              else
                void onOpenPath(row.path).then((out) => {
                  if (!out.accepted) onPick(row.path);
                });
              onClose();
            }}
            onAddProject={(_group, query) => setBrowse(query || project || "")}
            labels={{
              picker: (name) => `${t("draft.project")}: ${name}`,
              none: onNone ? t("draft.none") : t("draft.chooseProject"),
              search: t("draft.projectSearch"),
              empty: t("projects.noMatches"),
              add: t("draft.browseFolders"),
            }}
          />
        </DialogContent>
      )}
      {browse !== null && (
        <ProjectFolders
          client={client}
          start={browse}
          onOpenPath={onOpenPath}
          onClose={onClose}
          onCancel={() => {
            setBrowse(null);
            setPickerOpen(true);
          }}
        />
      )}
    </>
  );
}

function pickerProject(row: ProjectRow, masked: boolean, branch: string | undefined) {
  return {
    id: row.id,
    path: row.path,
    name: row.name,
    detail: (
      <span className="flex items-center gap-3">
        {branch && (
          <span className="hidden min-w-0 items-center gap-1 sm:flex">
            <HugeiconsIcon icon={GitBranchIcon} strokeWidth={2} className="size-3 shrink-0" />
            <span className="truncate">{branch}</span>
          </span>
        )}
        {row.active > 0 && <span className="shrink-0">{relative(row.active)}</span>}
      </span>
    ),
    ...(row.hint ? { hint: row.hint } : {}),
    ...(row.unavailable ? { unavailable: privateText(row.unavailable, masked) } : {}),
  };
}
