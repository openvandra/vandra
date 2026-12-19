import { Folder01Icon, FolderAddIcon, Search01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Session } from "@vandra/app";
import { useState } from "react";
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Masked, MaskedFolder, MaskedTitle, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { looksAbsolute } from "./folders.ts";
import { NodeName } from "./NodeLabel.tsx";
import { inLists, sessionHeading, sessionTitle } from "./projects.ts";
import { type ProjectRow, visibleProjects } from "./projectsList.ts";
import { titleHas } from "./search.ts";

// shown is how many of a kind show before the reader types.
const shown = 6;

// MachineFound is what a search finds on one machine.
type MachineFound = {
  node: string;
  projects: ProjectRow[];
  conversations: { id: string; session: Session }[];
};

export type SearchFound = {
  // machines are those with finds: node's first, then as order has them.
  machines: MachineFound[];
  // path is a folder typed to add on node, no project's yet.
  path: string;
};

// searchFound is what a search finds, by machine: projects, those only in
// the agents' history too, by name or path, and conversations by title,
// the latest first; on every machine, or before the reader types, the
// latest few on node. A typed path no project has is a folder to add on
// node.
export function searchFound(
  rows: ProjectRow[],
  sessions: { id: string; row: Session }[],
  text: string,
  node: string,
  order: readonly string[] = [],
): SearchFound {
  const query = text.trim();
  const on = query ? "" : node;
  const projects = visibleProjects(rows, query, on, "recent");
  const conversations = sessions
    .filter(({ id, row }) => (!on || id.startsWith(`${on}:`)) && inLists(row))
    .filter(({ row }) => titleHas(sessionTitle(row), query))
    .sort((a, b) => Number(b.row.createdMs - a.row.createdMs))
    .map(({ id, row }) => ({ id, session: row }));
  const keys = [node, ...order.filter((k) => k !== node)];
  for (const key of [
    ...projects.map((p) => p.node.key),
    ...conversations.map((c) => c.id.slice(0, 64)),
  ])
    if (!keys.includes(key)) keys.push(key);
  const machines = keys
    .map((key) => ({
      node: key,
      projects: projects.filter((p) => p.node.key === key),
      conversations: conversations.filter((c) => c.id.startsWith(`${key}:`)),
    }))
    .map((m) =>
      query
        ? m
        : {
            ...m,
            projects: m.projects.slice(0, shown),
            conversations: m.conversations.slice(0, shown),
          },
    )
    .filter((m) => m.projects.length + m.conversations.length > 0);
  const typed = query.startsWith("~") || looksAbsolute(query);
  return {
    machines,
    path: typed && !rows.some((r) => r.node.key === node && r.path === query) ? query : "",
  };
}

// SearchDialog finds a project or a conversation on any machine, by
// machine, a folder to add on the machine in view, or opens the search of
// every message.
export function SearchDialog({
  open,
  onOpenChange,
  rows,
  sessions,
  machines,
  nodeKey,
  onProject,
  onConversation,
  onAddPath,
  onMessages,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  rows: ProjectRow[];
  sessions: { id: string; row: Session }[];
  // machines are every machine, by key, with its name and system, in the
  // sidebar's order.
  machines: { key: string; name: string; os?: string | undefined }[];
  nodeKey: string;
  // onProject opens a project's page, adding one known only from history.
  onProject: (row: ProjectRow) => void;
  onConversation: (id: string) => void;
  onAddPath: (path: string) => void;
  onMessages: (text: string) => void;
}) {
  const masked = useMasking();
  const [text, setText] = useState("");
  const found = searchFound(
    rows,
    sessions,
    text,
    nodeKey,
    machines.map((m) => m.key),
  );
  const named = new Map(machines.map((m) => [m.key, m]));
  const close = () => {
    onOpenChange(false);
    setText("");
  };
  return (
    <CommandDialog
      // Wide enough for a project's path, and as tall whatever it finds.
      size="wide"
      title={t("search.title")}
      description={t("search.dialog")}
      open={open}
      onOpenChange={(next) => {
        if (!next) setText("");
        onOpenChange(next);
      }}
    >
      <Command shouldFilter={false}>
        <CommandInput
          // cmdk fixes the type to text and exposes the underlying input by ref.
          ref={(input) => {
            if (input) input.type = masked ? "password" : "text";
          }}
          value={text}
          onValueChange={setText}
          placeholder={t("search.dialog")}
          aria-label={t("search.dialog")}
        />
        <CommandList>
          <CommandEmpty>{t("search.nothing")}</CommandEmpty>
          {found.path && (
            <CommandGroup>
              <CommandItem
                value={`path:${found.path}`}
                onSelect={() => {
                  onAddPath(found.path);
                  close();
                }}
              >
                <HugeiconsIcon icon={FolderAddIcon} strokeWidth={2} />
                <span className="min-w-0 flex-1 truncate">
                  {t("search.addFolder", { path: masked ? "***" : found.path })}
                </span>
              </CommandItem>
            </CommandGroup>
          )}
          {found.machines.map((m) => (
            <CommandGroup
              key={m.node}
              // One machine's needs no name; several are told apart.
              {...(found.machines.length > 1 || m.node !== nodeKey
                ? { heading: <NodeName node={named.get(m.node) ?? { key: m.node, name: "" }} /> }
                : {})}
            >
              {m.projects.map((row) => (
                <CommandItem
                  key={row.id}
                  value={`project:${row.id}`}
                  disabled={!!row.unavailable}
                  onSelect={() => {
                    onProject(row);
                    close();
                  }}
                >
                  <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
                  <span className="min-w-0 truncate">
                    <MaskedFolder name={row.name} path={row.path} />
                  </span>
                  {row.hint && (
                    <span className="min-w-0 truncate text-muted-foreground">
                      <Masked value={row.hint} />
                    </span>
                  )}
                </CommandItem>
              ))}
              {m.conversations.map(({ id, session }) => (
                <CommandItem
                  key={id}
                  value={`conversation:${id}`}
                  onSelect={() => {
                    onConversation(id);
                    close();
                  }}
                >
                  {agentIcon(session.agent)}
                  <span className="min-w-0 flex-1 truncate">
                    <MaskedTitle {...sessionHeading(session)} />
                  </span>
                </CommandItem>
              ))}
            </CommandGroup>
          ))}
          {text.trim() && (
            <CommandGroup>
              <CommandItem
                value="messages"
                onSelect={() => {
                  onMessages(text.trim());
                  close();
                }}
              >
                <HugeiconsIcon icon={Search01Icon} strokeWidth={2} />
                <span className="min-w-0 flex-1 truncate">
                  {t("search.inMessages", { text: masked ? "***" : text.trim() })}
                </span>
              </CommandItem>
            </CommandGroup>
          )}
        </CommandList>
      </Command>
    </CommandDialog>
  );
}
