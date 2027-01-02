import { ShareLevel } from "@vandra/app";
import { AgentAppColumn, AgentAppDock, Button, Text } from "agentui/native";
import { type JSX, Scroll, signal, View } from "nsh";
import { sharedText, t } from "./messages.ts";
import { SessionView } from "./SessionView.tsx";

const MIN_REQUEST_HEIGHT = 64;

export function GuestConversation(props: {
  title: string;
  sharer: string;
  level: ShareLevel;
  expiresMs: bigint;
  state: "connecting" | "connected" | "offline" | "ended";
  session?: Parameters<typeof SessionView>[0];
  request?: JSX.Element;
  /** How many cards and checks `request` shows; without it, the session's open requests. */
  requestCount?: number;
  composer?: JSX.Element;
  error?: string;
  onRemove?: () => void;
}) {
  const rootH = signal(0);
  const topNaturalH = signal(0);
  const dockOuterH = signal(0);
  const dockInnerH = signal(0);
  const composerH = signal(0);
  const docked = () => props.state === "connected";
  const requestCount = () =>
    props.requestCount ?? props.session?.requests.filter((r) => !r.answer).length ?? 0;
  const multipleRequests = () => requestCount() > 1;
  const dockPad = () => Math.max(0, dockOuterH() - dockInnerH());
  const composerHeight = () => (props.composer ? composerH() : 0);
  // Reserve one button row plus margin for open requests when height is tight,
  // compressing the top description first while keeping the composer. A height
  // measured under a cap must not feed this, or the cap could never grow back.
  const minRequestH = () => {
    const total = rootH();
    if (!docked() || !requestCount() || total <= 0) return 0;
    return Math.min(MIN_REQUEST_HEIGHT, Math.max(0, total - composerHeight() - dockPad()));
  };
  const topAllowedH = () => {
    const total = rootH();
    const natural = topNaturalH();
    if (!docked() || total <= 0 || natural <= 0) return undefined;
    const roomForTop = Math.max(0, total - minRequestH() - composerHeight() - dockPad());
    return roomForTop < natural ? roomForTop : undefined;
  };
  // Cap a single card to the dock's actual room so its own header/footer stay
  // pinned and only its body scrolls; drop the cap for multiple cards so the
  // outer scroll list scrolls without remounting props.request.
  const maxRequestRoom = () => {
    const total = rootH();
    if (total <= 0) return 0;
    const top = topAllowedH() ?? topNaturalH();
    return Math.max(0, total - top - composerHeight() - dockPad());
  };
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
    <View
      class="flex-1 min-h-0"
      onLayout={({ bounds: { size } }) => {
        if (Math.abs(rootH() - size.height) > 0.25) rootH.set(size.height);
      }}
    >
      <View
        testID="guest-top"
        class="shrink-0 overflow-hidden"
        style={topAllowedH() !== undefined ? { height: topAllowedH() } : {}}
      >
        <View
          class="shrink-0"
          onLayout={({ bounds: { size } }) => {
            if (Math.abs(topNaturalH() - size.height) > 0.25) topNaturalH.set(size.height);
          }}
        >
          <AgentAppColumn>
            <View class="gap-2 p-4">
              <View class="flex-row items-center justify-between gap-2">
                <Text class="min-w-0 flex-1 truncate">{props.title}</Text>
                <If when={props.onRemove}>
                  <Button variant="outline" class="shrink-0" onPress={() => props.onRemove?.()}>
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
                <Text testID="guest-offline" tone="muted">
                  {sharedText("guest.offline")}
                </Text>
              </If>
              <If when={props.state === "connecting"}>
                <Text tone="muted">{sharedText("guest.opening")}</Text>
              </If>
            </View>
          </AgentAppColumn>
        </View>
      </View>
      <If when={Boolean(props.session) && props.state !== "ended"}>
        <View class="flex-1 min-h-0">
          <SessionView
            items={props.session?.items ?? []}
            session={props.session?.session}
            sessionKey={props.session?.sessionKey}
            transcriptBase={props.session?.transcriptBase}
            catchingUp={props.session?.catchingUp}
            liveIds={props.session?.liveIds}
            attachments={props.session?.attachments}
            media={props.session?.media}
            mediaRevision={props.session?.mediaRevision}
            onNearMedia={props.session?.onNearMedia}
            onLoadMedia={props.session?.onLoadMedia}
            onDownloadFile={props.session?.onDownloadFile}
            canDownloadFile={props.session?.canDownloadFile}
            onPreviewFile={props.session?.onPreviewFile}
            downloadState={props.session?.downloadState}
            downloadBusy={props.session?.downloadBusy}
            onClearDownloadError={props.session?.onClearDownloadError}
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
            transcriptRevision={props.session?.transcriptRevision}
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
            a2uiHint={t("guest.replyByTyping")}
          />
        </View>
      </If>
      <If when={props.state === "connected"}>
        <View
          class="w-full min-w-0 min-h-0 shrink"
          onLayout={({ bounds: { size } }) => {
            if (Math.abs(dockOuterH() - size.height) > 0.25) dockOuterH.set(size.height);
          }}
        >
          <AgentAppDock>
            <View
              class="w-full min-w-0 min-h-0 shrink"
              onLayout={({ bounds: { size } }) => {
                if (Math.abs(dockInnerH() - size.height) > 0.25) dockInnerH.set(size.height);
              }}
            >
              <Scroll
                testID="guest-requests"
                keyboardShouldPersistTaps="handled"
                class="w-full min-w-0 min-h-0 shrink"
                style={minRequestH() > 0 ? { minHeight: minRequestH() } : {}}
              >
                <View
                  class={
                    multipleRequests() ? "w-full gap-2 shrink-0" : "w-full min-w-0 min-h-0 shrink"
                  }
                  style={
                    !multipleRequests() && maxRequestRoom() > 0
                      ? { maxHeight: maxRequestRoom() }
                      : {}
                  }
                >
                  {props.request}
                </View>
              </Scroll>
              <If when={Boolean(props.composer)}>
                <View
                  class="shrink-0"
                  onLayout={({ bounds: { size } }) => {
                    if (Math.abs(composerH() - size.height) > 0.25) composerH.set(size.height);
                  }}
                >
                  {props.composer}
                </View>
              </If>
            </View>
          </AgentAppDock>
        </View>
      </If>
    </View>
  );
}
