import { ShareLevel } from "@vandra/app";
import { AgentAppColumn, AgentAppDock, Button, Text } from "agentui/native";
import { type JSX, View } from "nsh";
import { sharedText } from "./messages.ts";
import { SessionView } from "./SessionView.tsx";

export function GuestConversation(props: {
  title: string;
  sharer: string;
  level: ShareLevel;
  expiresMs: bigint;
  state: "connecting" | "connected" | "offline" | "ended";
  session?: Parameters<typeof SessionView>[0];
  request?: JSX.Element;
  composer?: JSX.Element;
  error?: string;
  onRemove?: () => void;
}) {
  const access = () =>
    sharedText(
      props.level === ShareLevel.MESSAGE
        ? "guest.message"
        : props.level === ShareLevel.APPROVE
          ? "guest.approve"
          : props.level === ShareLevel.MANAGE
            ? "guest.manage"
            : "guest.view",
    );
  return (
    <View class="flex-1 min-h-0">
      <AgentAppColumn>
        <View class="gap-2 p-4">
          <View class="flex-row items-center justify-between">
            <Text>{props.title}</Text>
            <If when={props.onRemove}>
              <Button variant="outline" onPress={() => props.onRemove?.()}>
                {sharedText("queue.remove")}
              </Button>
            </If>
          </View>
          <Text tone="muted" size="sm">
            {sharedText("guest.shares").replace("{name}", props.sharer)} · {access()} ·{" "}
            {props.expiresMs
              ? sharedText("guest.until").replace(
                  "{date}",
                  new Date(Number(props.expiresMs)).toLocaleDateString(),
                )
              : sharedText("guest.never")}
          </Text>
          <If when={props.error}>
            <Text tone="destructive">{props.error ?? ""}</Text>
          </If>
          <If when={props.state === "ended"}>
            <Text tone="muted">{sharedText("guest.ended")}</Text>
          </If>
          <If when={props.state === "offline"}>
            <Text tone="muted">{sharedText("guest.offline")}</Text>
          </If>
          <If when={props.state === "connecting"}>
            <Text tone="muted">{sharedText("guest.opening")}</Text>
          </If>
        </View>
      </AgentAppColumn>
      <If when={Boolean(props.session) && props.state !== "ended"}>
        <View class="flex-1 min-h-0">
          <SessionView
            items={props.session?.items ?? []}
            session={props.session?.session}
            transcriptBase={props.session?.transcriptBase}
            catchingUp={props.session?.catchingUp}
            liveIds={props.session?.liveIds}
            attachments={props.session?.attachments}
            media={props.session?.media}
            onNearMedia={props.session?.onNearMedia}
            onLoadMedia={props.session?.onLoadMedia}
            onDownloadFile={props.session?.onDownloadFile}
            modelName={props.session?.modelName}
            nameVia={props.session?.nameVia}
            onFork={props.session?.onFork}
            forkableIds={props.session?.forkableIds}
            onEdit={props.session?.onEdit}
            canOpenMessageParty={props.session?.canOpenMessageParty}
            onOpenMessageParty={props.session?.onOpenMessageParty}
            onShowLocalPath={props.session?.onShowLocalPath}
            editableIds={props.session?.editableIds}
            turnRecords={props.session?.turnRecords}
            turnsReady={props.session?.turnsReady}
            itemOffsets={props.session?.itemOffsets}
            transcriptEpoch={props.session?.transcriptEpoch}
            selection={props.session?.selection}
            requests={props.session?.requests ?? []}
            running={props.session?.running ?? false}
            runningSince={props.session?.runningSince}
            connected={props.session?.connected ?? false}
            moreHistory={props.session?.moreHistory ?? false}
            loadingHistory={props.session?.loadingHistory ?? false}
            historyLimited={props.session?.historyLimited ?? false}
            onLoadEarlier={() => props.session?.onLoadEarlier()}
            onFollowChange={props.session?.onFollowChange}
          />
        </View>
      </If>
      <If when={props.state === "connected"}>
        <AgentAppDock>
          {props.request}
          {props.composer}
        </AgentAppDock>
      </If>
    </View>
  );
}
