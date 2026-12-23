import { renameNode } from "@vandra/app";
import type { NodeClient } from "../node/nodes.ts";
import { t } from "../shared/messages.ts";
import { validMachineName } from "./devices.ts";
import { RenameNetworkItemDialog } from "./RenameNetworkItemDialog.tsx";

export function RenameMachineDialog({ node, onClose }: { node: NodeClient; onClose: () => void }) {
  return (
    <RenameNetworkItemDialog
      current={node.entry.name}
      validate={(typed) =>
        typed.trim() && !validMachineName(typed) ? t("machine.invalidName") : undefined
      }
      title={t("machine.rename")}
      saveName={async (name) => {
        await renameNode(node.client, name);
        return undefined;
      }}
      onClose={onClose}
    />
  );
}
