import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import { useState } from "react";
import { ProjectPicker } from "@/components/agent-app/project-picker";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useDialogFocus } from "../shared/focusOnOpen.ts";
import { t } from "../shared/messages.ts";
import { ProjectFolders } from "./ProjectFolders.tsx";
import { type ProjectRow, visibleProjects } from "./projectsList.ts";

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
  const selected = rows.find((row) => row.node.key === nodeKey && row.path === project);
  const dialogFocus = useDialogFocus();
  return (
    <>
      {browse === null && (
        <DialogContent
          {...dialogFocus}
          data-slot="project-dialog"
          closeLabel={t("folders.close")}
          aria-describedby={undefined}
        >
          <DialogHeader>
            <DialogTitle>{t("draft.chooseProjectTitle")}</DialogTitle>
          </DialogHeader>
          <ProjectPicker
            variant="outline"
            projects={matches.map(pickerProject)}
            selected={selected ? pickerProject(selected) : undefined}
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
              none: t("draft.none"),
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
          onCancel={() => setBrowse(null)}
        />
      )}
    </>
  );
}

function pickerProject(row: ProjectRow) {
  return {
    id: row.id,
    path: row.path,
    name: row.name,
    ...(row.hint ? { hint: row.hint } : {}),
    ...(row.unavailable ? { unavailable: row.unavailable } : {}),
  };
}
