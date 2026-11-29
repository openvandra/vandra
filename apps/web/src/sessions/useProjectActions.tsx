import type { CommandOutcome } from "@bowl42/keywire/state";
import { FolderRemoveIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { listDirectories } from "@vandra/app";
import { useState } from "react";
import type { AppConversation } from "@/components/agent-app/agent-app-sidebar";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { toast } from "@/components/ui/toast";
import { t } from "../shared/messages.ts";
import type { NodeModel } from "./nodeModels.ts";
import { folderName } from "./projectHints.ts";
import { rememberProject } from "./projectPreference.ts";
import { navigate } from "./route.ts";

export function useProjectActions(models: Map<string, NodeModel>, selected: string, entry: string) {
  const [error, setError] = useState("");
  // addAndOpen opens the added project's page, or a new conversation in it
  // when that is what the project was added for. It leaves a rejection to
  // its caller, which shows it in place.
  const addAndOpen = async (
    path: string,
    node = selected,
    open: "project" | "new" = "project",
  ): Promise<CommandOutcome> => {
    setError("");
    const out = await models.get(node)!.commands.addProject(path);
    if (!out.accepted) return out;
    // The Node keeps a project under its real path; one added through a
    // link opens there.
    path = await listDirectories(models.get(node)!.client, path).then(
      (dir) => dir.path,
      () => path,
    );
    rememberProject(node, path);
    const there = node === entry ? {} : { node };
    navigate(
      open === "new"
        ? { kind: "new", project: path, ...there }
        : { kind: "project", path, ...there },
    );
    return out;
  };
  // add adds a project the page already shows, staying on the page.
  const add = async (node: string, path: string) => {
    setError("");
    const out = await models.get(node)!.commands.addProject(path);
    if (!out.accepted) setError(t("command.rejected", { message: out.message }));
  };
  // remove says what it took from the sidebar, with a way back: a project
  // is one press from going, its conversations with it.
  const remove = async (
    node: string,
    project: { path: string; conversations?: AppConversation[] },
  ) => {
    setError("");
    const out = await models.get(node)!.commands.removeProject(project.path);
    if (!out.accepted) {
      setError(t("command.rejected", { message: out.message }));
      return;
    }
    // Those at work stay until their turns end.
    const n = (project.conversations ?? []).filter(
      (c) => c.status !== "running" && c.status !== "waiting",
    ).length;
    toast.add({
      title: t("project.removed", { name: folderName(project.path) }),
      ...(n > 0 ? { description: t("project.removedConversations", { n: String(n) }) } : {}),
      actionProps: {
        children: t("project.undo"),
        onClick: () => void add(node, project.path),
      },
    });
  };
  const projectMenu = (project: {
    id: string;
    path: string;
    conversations?: AppConversation[];
  }) => {
    const node = project.id.slice(0, 64);
    return (
      <DropdownMenuItem onClick={() => void remove(node, project)}>
        <HugeiconsIcon icon={FolderRemoveIcon} strokeWidth={2} />
        {t("project.remove")}
      </DropdownMenuItem>
    );
  };
  return { error, addAndOpen, add, projectMenu };
}
