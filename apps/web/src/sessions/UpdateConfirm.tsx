import { cancelAgentOperation } from "@vandra/app";
import { useState } from "react";
import { StatusMark } from "@/components/status-mark";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import type { NodeClient } from "../node/nodes.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { useMachineAgents } from "./useMachineAgents.ts";

// UpdateConfirm asks whether to update nodes, which refused for agents at
// work, anyway; it lists the installs under way there, each to stop.
export function UpdateConfirm({
  nodes,
  busy = false,
  onCancel,
  onConfirm,
}: {
  nodes: NodeClient[];
  busy?: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const masked = useMasking();
  return (
    <AlertDialog open={nodes.length > 0} onOpenChange={(open) => !open && !busy && onCancel()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("update.runningTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("update.runningHint", {
              name: masked ? "***" : nodes.map((n) => n.entry.name).join(", "),
            })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <ItemGroup>
          {nodes.map((node) => (
            <Installs key={node.entry.key} node={node} named={nodes.length > 1} />
          ))}
        </ItemGroup>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>{t("dialog.cancel")}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" disabled={busy} onClick={onConfirm}>
            {t("update.anyway")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// Installs are node's agent installs and updates under way: the Node
// ends one canceled, and its row goes.
function Installs({ node, named }: { node: NodeClient; named: boolean }) {
  const masked = useMasking();
  const managed = useMachineAgents(node.client);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const stop = async (operation: string) => {
    setErrors(({ [operation]: _, ...rest }) => rest);
    let message: string | undefined;
    try {
      const out = await cancelAgentOperation(node.client, operation);
      if (!out.accepted) message = out.message || out.code;
    } catch (e) {
      message = e instanceof Error ? e.message : String(e);
    }
    if (message) setErrors((all) => ({ ...all, [operation]: message }));
  };
  return managed?.lines.map((line) => {
    const op = line.operation;
    if (!op) return null;
    const action = line.action?.kind === "cancel" ? line.action : undefined;
    return (
      <Item key={op.id} size="compact">
        <ItemContent className="min-w-0">
          <ItemTitle className="font-normal">
            <span className="min-w-0 truncate">
              {named ? `${masked ? "***" : node.entry.name} · ${line.name}` : line.name}
            </span>
          </ItemTitle>
          {errors[op.id] ? (
            <ItemDescription role="alert" className="text-destructive">
              {privateText(errors[op.id]!, masked)}
            </ItemDescription>
          ) : (
            <ItemDescription>{privateText(line.status.label, masked)}</ItemDescription>
          )}
        </ItemContent>
        <ItemActions>
          {action && (
            <Button size="xs" variant="ghost" onClick={() => void stop(action.operation)}>
              {t("update.stopInstall")}
            </Button>
          )}
          <StatusMark
            tone={line.status.tone}
            busy={line.status.busy}
            label={privateText(line.status.label, masked)}
          />
        </ItemActions>
      </Item>
    );
  });
}
