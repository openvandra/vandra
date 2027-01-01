import { type Update, UpdateState } from "@vandra/app";
import {
  AgentAppPage,
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  Button,
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Switch,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import { updateOffered } from "../client/bulk-updates.ts";
import type { NetworkSettingsClient, NetworkSettingsSnapshot } from "../client/network-settings.ts";
import { sharedText } from "./messages.ts";
import { StopWaiting } from "./StopWaiting.tsx";
import { WriteRecoveryPanel } from "./WriteRecovery.tsx";

export type NodeUpdate = {
  key: string;
  name: string;
  update?: Update;
  pending?: boolean;
  disabled?: boolean;
  agents?: string;
  peer?: NetworkSettingsClient;
  pendingActions?: ReadonlySet<string>;
  recoveries?: NetworkSettingsSnapshot["recoveries"];
  checking?: boolean;
  installing?: boolean;
  togglingAuto?: boolean;
  error?: string;
  running?: boolean;
};

export type AppUpdate = {
  installed: string;
  state: "checking" | "available" | "downloading" | "ready" | "current" | "error";
  available?: string;
  notes?: string;
  error?: string;
};

export { updateOffered };

function status(update: Update): string {
  switch (update.state) {
    case UpdateState.CHECKING:
      return sharedText("update.checking");
    case UpdateState.DOWNLOADING:
      return sharedText("update.downloading");
    case UpdateState.READY:
      return sharedText(update.restarts ? "update.restarting" : "update.restart");
    case UpdateState.ERROR:
      return update.error;
  }
  if (update.available)
    return update.unsupported
      ? sharedText("update.availableElsewhere")
          .replace("{version}", update.available)
          .replace("{why}", update.unsupported)
      : sharedText("update.available").replace("{version}", update.available);
  if (update.unsupported) return update.unsupported;
  return update.checkedMs
    ? sharedText("update.current").replace(
        "{when}",
        new Date(Number(update.checkedMs)).toLocaleString(),
      )
    : sharedText("update.unchecked");
}

export function UpdatesPage(props: {
  nodes: readonly NodeUpdate[];
  app?: AppUpdate;
  updateAllCount?: number;
  agentCount?: number;
  onCheckAll?: () => void;
  checkingAll?: boolean;
  updateAllPending?: boolean;
  onUpdateAll?: () => void;
  onCheckApp?: () => void;
  onInstallApp?: () => void;
  onCheck?: (key: string) => void;
  onInstall?: (key: string, force: boolean, confirm?: () => void) => void;
  onAutoCheck?: (key: string, enabled: boolean) => void;
  onOpenNotes?: (url: string) => void;
  onDismissRunning?: (key: string) => void;
}) {
  const confirming = signal<string>();
  const selected = () => props.nodes.find((node) => node.key === confirming());
  const appStatus = () => {
    switch (props.app?.state) {
      case "available":
        return sharedText("appUpdate.available");
      case "downloading":
        return sharedText("appUpdate.downloading");
      case "ready":
        return sharedText("appUpdate.installing");
      case "current":
        return sharedText("appUpdate.current");
      case "error":
        return props.app.error || sharedText("appUpdate.failed");
      default:
        return sharedText("appUpdate.checking");
    }
  };
  return (
    <AgentAppPage title={sharedText("update.title")}>
      <FieldGroup>
        <If when={props.app}>
          <Field>
            <FieldContent>
              <FieldLabel
                text={sharedText("appUpdate.version").replace(
                  "{version}",
                  props.app?.installed ?? "",
                )}
              />
              <FieldDescription>{appStatus()}</FieldDescription>
            </FieldContent>
            <View class="flex-row gap-2">
              <If
                when={props.app?.state === "available"}
                else={
                  <Button
                    variant="outline"
                    disabled={
                      !props.onCheckApp ||
                      props.app?.state === "checking" ||
                      props.app?.state === "downloading" ||
                      props.app?.state === "ready"
                    }
                    onPress={() => props.onCheckApp?.()}
                  >
                    {sharedText("appUpdate.check")}
                  </Button>
                }
              >
                <Button
                  testID="app-update-install"
                  disabled={!props.onInstallApp}
                  onPress={() => props.onInstallApp?.()}
                >
                  {sharedText("appUpdate.install").replace("{version}", props.app?.available ?? "")}
                </Button>
              </If>
              <If when={props.app?.notes && props.onOpenNotes}>
                <Button
                  variant="outline"
                  onPress={() => {
                    const notes = props.app?.notes;
                    if (notes) props.onOpenNotes?.(notes);
                  }}
                >
                  {sharedText("update.notes")}
                </Button>
              </If>
            </View>
          </Field>
        </If>
        <If when={props.onCheckAll}>
          <Button
            variant="outline"
            disabled={props.updateAllPending || props.checkingAll}
            onPress={() => props.onCheckAll?.()}
          >
            {sharedText(props.checkingAll ? "update.checking" : "machine.checkAll")}
          </Button>
        </If>
        <If when={props.updateAllPending}>
          <Text>{sharedText("machine.updating")}</Text>
        </If>
        <If when={(props.updateAllCount ?? 0) > 0 && props.onUpdateAll}>
          <Button
            disabled={props.updateAllPending || props.checkingAll}
            onPress={() => props.onUpdateAll?.()}
          >
            {sharedText(
              props.agentCount === 0
                ? "machine.updateVandra"
                : props.agentCount === props.updateAllCount
                  ? "machine.updateAgents"
                  : "machine.updateAll",
            ).replace("{n}", String(props.updateAllCount))}
          </Button>
        </If>
        <Each of={props.nodes} key={(node) => node.key}>
          {(node) => (
            <Field>
              <FieldContent>
                <FieldLabel text={node().name} />
                <If when={node().update}>
                  <FieldDescription>
                    {sharedText("update.version").replace("{version}", node().update!.version)}
                  </FieldDescription>
                  <FieldDescription>{status(node().update!)}</FieldDescription>
                </If>
                <If when={node().agents}>
                  <FieldDescription>{node().agents}</FieldDescription>
                </If>
                <If when={node().error}>
                  <FieldError>{node().error}</FieldError>
                </If>
              </FieldContent>
              <View class="flex-row gap-2">
                <Button
                  testID={`update-check-${node().key}`}
                  variant="outline"
                  disabled={
                    node().disabled || !props.onCheck || (node().checking ?? node().pending)
                  }
                  onPress={() => props.onCheck?.(node().key)}
                >
                  {sharedText("update.check")}
                </Button>
                <If when={updateOffered(node().update)}>
                  <Button
                    testID={`update-install-${node().key}`}
                    disabled={
                      node().disabled || !props.onInstall || (node().installing ?? node().pending)
                    }
                    onPress={() => {
                      const key = node().key;
                      props.onInstall?.(key, false, () => {
                        if (!confirming()) confirming.set(key);
                      });
                    }}
                  >
                    {sharedText("update.install").replace("{version}", node().update!.available)}
                  </Button>
                </If>
                <If when={node().update?.notes && props.onOpenNotes}>
                  <Button
                    variant="outline"
                    onPress={() => props.onOpenNotes?.(node().update!.notes)}
                  >
                    {sharedText("update.notes")}
                  </Button>
                </If>
              </View>
              <If when={node().update}>
                <Field orientation="horizontal">
                  <FieldLabel text={sharedText("update.auto")} />
                  <Switch
                    checked={node().update!.autoCheck}
                    disabled={
                      node().disabled ||
                      !props.onAutoCheck ||
                      (node().togglingAuto ?? node().pending)
                    }
                    onCheckedChange={(event) => props.onAutoCheck?.(node().key, event.checked)}
                  />
                </Field>
              </If>
              <If when={node().peer}>
                <WriteRecoveryPanel actions={node().recoveries} connected={!!node().peer} />
                <StopWaiting
                  actions={node().pendingActions}
                  onStop={(key) => node().peer?.stopWaiting(key)}
                />
              </If>
              <If when={node().running}>
                <Button variant="outline" onPress={() => confirming.set(node().key)}>
                  {sharedText("update.runningTitle")}
                </Button>
              </If>
            </Field>
          )}
        </Each>
      </FieldGroup>
      <AlertDialog
        open={!!confirming() && !!selected()}
        onOpenChange={(event) => {
          // Escape always cancels; never forces install.
          if (!event.open) {
            const key = confirming();
            confirming.set(undefined);
            if (key) props.onDismissRunning?.(key);
          }
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle text={sharedText("update.runningTitle")} />
          <AlertDialogDescription
            text={sharedText("update.runningHint").replace("{name}", selected()?.name ?? "")}
          />
        </AlertDialogHeader>
        <Text>{selected()?.name ?? ""}</Text>
        <AlertDialogFooter>
          <View class="flex-row gap-2">
            <Button
              variant="outline"
              onPress={() => {
                const key = confirming();
                confirming.set(undefined);
                if (key) props.onDismissRunning?.(key);
              }}
            >
              {sharedText("dialog.cancel")}
            </Button>
            <Button
              variant="destructive"
              disabled={
                selected()?.disabled ||
                !selected()?.running ||
                (selected()?.installing ?? selected()?.pending) ||
                !props.onInstall
              }
              onPress={() => {
                const key = confirming();
                confirming.set(undefined);
                if (key) props.onInstall?.(key, true);
              }}
            >
              {sharedText("update.anyway")}
            </Button>
          </View>
        </AlertDialogFooter>
      </AlertDialog>
    </AgentAppPage>
  );
}
