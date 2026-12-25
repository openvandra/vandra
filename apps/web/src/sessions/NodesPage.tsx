import type { Remote } from "@openvandra/keywire/state";
import { DEVICES, decodeDevice, decodeUpdate, UPDATE, UpdateState } from "@vandra/app";
import { useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { ItemGroup, ItemGroupLabel } from "@/components/ui/item";
import { useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { NodeConnectionMark, NodePathLabel } from "./ConnectionMark.tsx";
import { networkBack } from "./devicesBack.ts";
import { Facts } from "./Facts.tsx";
import { releaseVersion } from "./fetchNotes.ts";
import { HttpsServing } from "./HttpsServing.tsx";
import { InviteRow } from "./InviteRow.tsx";
import { JoiningSettings } from "./JoiningSettings.tsx";
import { LanServing } from "./LanServing.tsx";
import { LendingSettings } from "./LendingSettings.tsx";
import { MachineAgents } from "./MachineAgents.tsx";
import { MachineSettings } from "./MachineSettings.tsx";
import { machineOS } from "./machineOS.ts";
import { relative } from "./PastSessions.tsx";
import { RelayServing } from "./RelayServing.tsx";
import { ReleaseNotes } from "./ReleaseNotes.tsx";
import { RenameMachineDialog } from "./RenameMachineDialog.tsx";
import { ResourceSummary } from "./ResourceSummary.tsx";
import { updateFailure, updateOffered, updateRefused, updateStatus } from "./update.ts";
import { useUpdateInstall } from "./useUpdateInstall.tsx";

// NodesPage is one machine: its agents, how it is reached and its own
// settings. The machines are the area's sidebar.
export function NodesPage({
  node,
  entry,
  entryKey,
  ownKey,
  canRename,
}: {
  node: NodeClient;
  // entry is the Node this client came in through, which lists devices.
  entry: Remote;
  entryKey: string;
  ownKey: string;
  canRename: boolean;
}) {
  const [renaming, setRenaming] = useState(false);
  const online = node.entry.state === "connected";
  return (
    <>
      <AgentAppHeader />
      {renaming && <RenameMachineDialog node={node} onClose={() => setRenaming(false)} />}
      <AgentAppPage
        back={networkBack}
        actions={
          canRename &&
          online && (
            <Button variant="outline" size="sm" onClick={() => setRenaming(true)}>
              {t("devices.rename")}
            </Button>
          )
        }
        title={
          <span className="inline-flex max-w-full items-center gap-2">
            <NodeIcon os={node.entry.os} />
            <span className="truncate">
              <Masked value={node.entry.name} />
            </span>
            <NodeConnectionMark node={node} />
          </span>
        }
        description={<MachineFacts node={node} entry={entry} entryKey={entryKey} ownKey={ownKey} />}
      >
        {online && <ResourceSummary client={node.client} expanded />}
        {online && <MachineAgents client={node.client} />}
        {online && <LendingSettings client={node.client} />}
        {online && (
          <ItemGroup>
            <ItemGroupLabel render={(props) => <h2 {...props} />}>
              {t("machine.reached")}
            </ItemGroupLabel>
            <LanServing client={node.client} node={node.entry.key} />
            <HttpsServing client={node.client} node={node.entry.key} />
            <RelayServing client={node.client} />
            <InviteRow node={node.entry.key} />
          </ItemGroup>
        )}
        {online && <JoiningSettings client={node.client} />}
        <MachineSettings node={node} />
      </AgentAppPage>
    </>
  );
}

// MachineFacts is the machine's line under its name: its system, the
// Vandra it runs, how it is reached and a newer release to install.
function MachineFacts({
  node,
  entry,
  entryKey,
  ownKey,
}: {
  node: NodeClient;
  entry: Remote;
  entryKey: string;
  ownKey: string;
}) {
  const online = node.entry.state === "connected";
  const devices = useCollection(entry, DEVICES);
  const here = devices
    ?.map((r) => decodeDevice(r.data))
    .find((d) => d.app && d.key === ownKey)?.nodeKey;
  const rows = useCollection(node.client, UPDATE);
  const row = rows?.find((r) => r.id === UPDATE);
  const update = useMemo(() => (row ? decodeUpdate(row.data) : undefined), [row]);
  const updates = useMemo(
    () => (update ? { [node.entry.key]: update } : {}),
    [node.entry.key, update],
  );
  const { install, errors, uncertain, busy, dialog } = useUpdateInstall(entryKey, updates);
  const status = update && updateStatus(update, (ms) => relative(ms));
  const working =
    update?.state === UpdateState.CHECKING ||
    update?.state === UpdateState.DOWNLOADING ||
    update?.state === UpdateState.READY ||
    update?.state === UpdateState.ERROR;
  const retry = updateRefused(update);
  const failure = update && updateOffered(update) ? updateFailure(update) : undefined;
  const os = machineOS(node.entry.os, update?.osVersion);
  const masked = useMasking();
  const error = errors[node.entry.key] ?? uncertain[node.entry.key];
  return (
    <>
      <Facts
        items={[
          ...(update?.hostname && update.hostname !== node.entry.name
            ? [
                <span key="host" className="break-all">
                  <Masked value={update.hostname} />
                </span>,
              ]
            : []),
          ...(os ? [os] : []),
          ...(update?.arch ? [update.arch] : []),
          ...(update ? [t("machine.vandra", { version: update.version })] : []),
          here === node.entry.key ? (
            t("network.here")
          ) : online ? (
            <NodePathLabel key="path" node={node} />
          ) : (
            t("devices.offline")
          ),
          ...(!online && node.entry.lastSeen
            ? [t("machine.lastSeen", { when: relative(node.entry.lastSeen) })]
            : []),
          ...(update && updateOffered(update)
            ? [
                <Button
                  key="update"
                  variant="link"
                  size="xs"
                  className="h-auto px-0 text-foreground text-sm"
                  disabled={busy}
                  onClick={() => void install([node], false, retry ? update.availableSha256 : "")}
                >
                  {retry ? t("update.retry") : t("machine.updateTo", { version: update.available })}
                </Button>,
              ]
            : status && working
              ? [
                  <span key="status" className="flex min-w-0 items-center gap-2" role="status">
                    <StatusMark
                      tone={status.tone}
                      busy={status.busy}
                      label={privateText(status.text, masked)}
                    />
                    <span className="truncate">{privateText(status.text, masked)}</span>
                  </span>,
                ]
              : update?.available && update.unsupported
                ? [
                    // A release this Node cannot install itself: why, in its mark.
                    <span key="unsupported" className="flex min-w-0 items-center gap-2">
                      <StatusMark tone="info" label={update.unsupported} />
                      {t("machine.available", { version: update.available })}
                    </span>,
                  ]
                : []),
          ...(update && releaseVersion.test(update.available || update.version)
            ? [
                <ReleaseNotes
                  key="notes"
                  client={node.client}
                  version={update.available || update.version}
                />,
              ]
            : []),
          ...((error ?? failure)
            ? [
                <span key="error" role="status" className="text-destructive">
                  {privateText(error ?? failure ?? "", masked)}
                </span>,
              ]
            : []),
        ]}
      />
      {dialog}
    </>
  );
}
