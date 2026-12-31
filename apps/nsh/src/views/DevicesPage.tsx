import type { Device } from "@vandra/app";
import {
  AgentAppPage,
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  Button,
  Field,
  FieldDialog,
  FieldError,
  FieldLabel,
  Input,
  Text,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { deviceName } from "../shared/devices.ts";
import {
  type DeviceCommand,
  type DeviceOperation,
  DeviceRows,
  deviceActionBlocked,
} from "./DeviceRows.tsx";
import { t } from "./messages.ts";
import { WriteRecoveryPanel } from "./WriteRecovery.tsx";

export function DevicesPage(props: {
  devices: Device[];
  ownKey?: string;
  now?: number;
  manages?: (device: Device) => boolean;
  onRename?: (key: string, name: string) => Promise<void>;
  onStopRevoke?: (key: string) => void;
  onRevoke?: (key: string) => Promise<void>;
  onKeep?: (key: string) => Promise<void>;
  commands?: ReadonlyMap<string, DeviceCommand>;
  commandActions?: ReadonlyMap<string, ReadonlyMap<DeviceOperation, DeviceCommand>>;
  onCheckCommand?: (key: string, operation?: DeviceOperation) => Promise<void>;
  onDismissCommand?: (key: string, operation?: DeviceOperation) => void;
}) {
  const renaming = signal<Device | undefined>();
  const revoking = signal<Device | undefined>();
  const cancelRevoke = () => {
    const key = revoking()?.key;
    if (key) props.onStopRevoke?.(key);
    revoking.set(undefined);
  };
  const typed = signal("");
  let submittedName = "";
  const pendingSlots = signal<ReadonlySet<string>>(new Set());
  const checkingKeys = signal<ReadonlySet<string>>(new Set());
  const dialogError = signal("");
  const pageMessage = signal("");
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });

  const slotKey = (key: string, op: DeviceOperation) => `${key}:${op}`;
  const isSlotPending = (key: string | undefined, op: DeviceOperation): boolean => {
    if (!key) return false;
    if (pendingSlots().has(slotKey(key, op))) return true;
    const action = props.commandActions?.get(key)?.get(op);
    if (action) return action.phase === "pending";
    const collapsed = props.commands?.get(key);
    return collapsed?.operation === op && collapsed.phase === "pending";
  };
  const slotCommand = (key: string | undefined, op: DeviceOperation): DeviceCommand | undefined => {
    if (!key) return undefined;
    const action = props.commandActions?.get(key)?.get(op);
    if (action) return action;
    const collapsed = props.commands?.get(key);
    return collapsed?.operation === op ? collapsed : undefined;
  };
  const isSlotBlocked = (key: string | undefined, op: DeviceOperation): boolean => {
    return !!key && deviceActionBlocked(props, pendingSlots(), key, op);
  };
  const recoveries = (key?: string, op?: DeviceOperation) => {
    if (op) {
      const item = slotCommand(key, op)?.recovery;
      return item ? [item] : [];
    }
    return [...(props.commandActions?.values() ?? [])].flatMap((actions) =>
      [...actions.values()].flatMap((cmd) => (cmd.recovery ? [cmd.recovery] : [])),
    );
  };
  const finishRename = () => {
    if (deviceName(typed()) === submittedName) renaming.set(undefined);
  };
  const recovered = (action: string) => {
    if (disposed) return;
    if (action === `device:rename:${renaming()?.key}`) finishRename();
    if (action === `device:revoke:${revoking()?.key}`) revoking.set(undefined);
  };

  const check = (key: string, op?: DeviceOperation) => {
    if (!props.onCheckCommand) return;
    const cKey = op ? `${key}:${op}` : key;
    if (checkingKeys().has(cKey)) return;
    const next = new Set(checkingKeys());
    next.add(cKey);
    checkingKeys.set(next);
    void props
      .onCheckCommand(key, op)
      .then(() => {
        if (disposed) return;
        dialogError.set("");
        pageMessage.set("");
      })
      .catch((err) => {
        if (disposed) return;
        const msg = err instanceof Error ? err.message : String(err);
        if (renaming()?.key === key || revoking()?.key === key) dialogError.set(msg);
        else pageMessage.set(msg);
      })
      .finally(() => {
        if (disposed) return;
        const after = new Set(checkingKeys());
        after.delete(cKey);
        checkingKeys.set(after);
      });
  };

  const runAction = (
    device: Device,
    op: DeviceOperation,
    action: () => Promise<void>,
    onSuccessOpen?: () => void,
  ) => {
    const slot = slotKey(device.key, op);
    if (isSlotBlocked(device.key, op)) return;
    const next = new Set(pendingSlots());
    next.add(slot);
    pendingSlots.set(next);
    dialogError.set("");
    pageMessage.set("");
    void action()
      .then(() => {
        if (disposed) return;
        const stillOpen =
          (op === "rename" && renaming()?.key === device.key) ||
          (op === "revoke" && revoking()?.key === device.key);
        if (stillOpen) {
          onSuccessOpen?.();
        } else if (op === "rename" || op === "revoke") {
          const label = device.name || device.key.slice(0, 12);
          pageMessage.set(op === "rename" ? `${label} was renamed.` : `${label} was revoked.`);
        }
      })
      .catch((err) => {
        if (disposed || slotCommand(device.key, op)?.phase === "uncertain") return;
        const msg = err instanceof Error ? err.message : String(err);
        const stillOpen =
          (op === "rename" && renaming()?.key === device.key) ||
          (op === "revoke" && revoking()?.key === device.key);
        if (stillOpen) dialogError.set(msg);
        else pageMessage.set(msg);
      })
      .finally(() => {
        if (disposed) return;
        const after = new Set(pendingSlots());
        after.delete(slot);
        pendingSlots.set(after);
      });
  };

  const submitField = () => {
    const device = renaming();
    const name = deviceName(typed());
    if (!props.onRename || !device || !name || isSlotBlocked(device.key, "rename")) return;
    if (name === device.name) {
      renaming.set(undefined);
      return;
    }
    submittedName = name;
    runAction(device, "rename", () => props.onRename!(device.key, name), finishRename);
  };

  return (
    <AgentAppPage title={t("devices.title")}>
      <WriteRecoveryPanel
        actions={revoking() || renaming() ? [] : recoveries()}
        connected={!!props.onCheckCommand}
      />
      <DeviceRows
        devices={props.devices}
        ownKey={props.ownKey}
        now={props.now}
        manages={props.manages}
        commands={props.commands}
        commandActions={props.commandActions}
        pendingSlots={pendingSlots()}
        onCheckCommand={props.onCheckCommand ? check : undefined}
        onDismissCommand={
          props.onDismissCommand && !revoking() && !renaming()
            ? (key, op) => {
                props.onDismissCommand?.(key, op);
                pageMessage.set("");
              }
            : undefined
        }
        onRename={
          props.onRename
            ? (device) => {
                typed.set(device.name);
                dialogError.set("");
                renaming.set(device);
              }
            : undefined
        }
        onRevoke={
          props.onRevoke
            ? (device) => {
                dialogError.set("");
                revoking.set(device);
              }
            : undefined
        }
        onKeep={
          props.onKeep
            ? (device) => {
                runAction(device, "keep", () => props.onKeep!(device.key));
              }
            : undefined
        }
      />
      <If when={pageMessage()}>
        <FieldError>{pageMessage()}</FieldError>
      </If>
      <FieldDialog
        open={!!renaming()}
        onOpenChange={({ open }) => {
          if (!open) renaming.set(undefined);
        }}
        title={t("devices.renameTitle")}
        labels={{ save: t("devices.rename"), cancel: t("dialog.cancel") }}
        pending={isSlotPending(renaming()?.key, "rename")}
        canSave={
          !!props.onRename && !!deviceName(typed()) && !isSlotBlocked(renaming()?.key, "rename")
        }
        onSave={submitField}
      >
        <If when={!!renaming()}>
          <Field>
            <FieldLabel text={t("devices.name")} />
            <Input
              testID="device-name"
              value={typed()}
              onValueChange={(e) => typed.set(e.value)}
              onSubmit={submitField}
            />
            <If when={dialogError()}>
              <FieldError>{dialogError()}</FieldError>
            </If>
            <WriteRecoveryPanel
              actions={recoveries(renaming()?.key, "rename")}
              connected={!!props.onCheckCommand}
              onSuccess={recovered}
            />
            <If when={renaming() && slotCommand(renaming()?.key, "rename")?.phase === "uncertain"}>
              <View class="flex-row gap-2">
                <If
                  when={props.onCheckCommand && !slotCommand(renaming()?.key, "rename")?.recovery}
                >
                  <Button
                    variant="outline"
                    disabled={checkingKeys().has(`${renaming()!.key}:rename`)}
                    onPress={() => check(renaming()!.key, "rename")}
                  >
                    {t("devices.checkAgain")}
                  </Button>
                </If>
                <If when={props.onDismissCommand && slotCommand(renaming()?.key, "rename")?.error}>
                  <Button
                    variant="ghost"
                    onPress={() => {
                      props.onDismissCommand?.(renaming()!.key, "rename");
                      dialogError.set("");
                    }}
                  >
                    {t("devices.dismiss")}
                  </Button>
                </If>
              </View>
            </If>
          </Field>
        </If>
      </FieldDialog>
      <AlertDialog
        open={!!revoking()}
        onOpenChange={(event) => {
          // Escape / dismiss always cancels; never confirms revoke.
          if (!event.open) cancelRevoke();
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle text={t("devices.revokeTitle")} />
          <AlertDialogDescription
            text={t(revoking()?.key === props.ownKey ? "devices.revokeSelf" : "devices.revokeHint")}
          />
        </AlertDialogHeader>
        <Text>{revoking()?.name || revoking()?.key || ""}</Text>
        <If when={dialogError()}>
          <FieldError>{dialogError()}</FieldError>
        </If>
        <WriteRecoveryPanel
          actions={recoveries(revoking()?.key, "revoke")}
          connected={!!props.onCheckCommand}
          onSuccess={recovered}
        />
        <If when={revoking() && slotCommand(revoking()?.key, "revoke")?.phase === "uncertain"}>
          <View class="flex-row gap-2">
            <If when={props.onCheckCommand && !slotCommand(revoking()?.key, "revoke")?.recovery}>
              <Button
                variant="outline"
                disabled={checkingKeys().has(`${revoking()!.key}:revoke`)}
                onPress={() => check(revoking()!.key, "revoke")}
              >
                {t("devices.checkAgain")}
              </Button>
            </If>
            <If when={props.onDismissCommand && slotCommand(revoking()?.key, "revoke")?.error}>
              <Button
                variant="ghost"
                onPress={() => {
                  props.onDismissCommand?.(revoking()!.key, "revoke");
                  dialogError.set("");
                }}
              >
                {t("devices.dismiss")}
              </Button>
            </If>
          </View>
        </If>
        <AlertDialogFooter>
          <View class="flex-row gap-2">
            <Button testID="device-cancel-revoke" variant="outline" onPress={cancelRevoke}>
              {t("dialog.cancel")}
            </Button>
            <Button
              variant="destructive"
              testID="device-confirm-revoke"
              disabled={!props.onRevoke || isSlotBlocked(revoking()?.key, "revoke")}
              onPress={() => {
                const device = revoking();
                if (props.onRevoke && device && !isSlotBlocked(device.key, "revoke"))
                  runAction(
                    device,
                    "revoke",
                    () => props.onRevoke!(device.key),
                    () => revoking.set(undefined),
                  );
              }}
            >
              {t("devices.revoke")}
            </Button>
          </View>
        </AlertDialogFooter>
      </AlertDialog>
    </AgentAppPage>
  );
}
