import type { Device } from "@vandra/app";
import {
  Button,
  DropdownMenu,
  DropdownMenuItem,
  IconButton,
  Item,
  ItemActions,
  ItemContent,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
  StatusMark,
  Text,
} from "agentui/native";
import type { WriteRecovery } from "../client/write-recovery.ts";
import { deviceExpiry } from "./deviceExpiry.ts";
import { t } from "./messages.ts";
import { NodeIcon } from "./NodeIcon.tsx";

export type DeviceOperation = "rename" | "keep" | "revoke";
export type DeviceCommand = {
  operation: DeviceOperation;
  phase: "pending" | "uncertain" | "accepted" | "rejected";
  error?: string;
  recovery?: WriteRecovery;
};

type DeviceWrites = {
  commands?: ReadonlyMap<string, DeviceCommand>;
  commandActions?: ReadonlyMap<string, ReadonlyMap<DeviceOperation, DeviceCommand>>;
};
export function deviceActionBlocked(
  props: DeviceWrites,
  pending: ReadonlySet<string> | undefined,
  key: string,
  operation: DeviceOperation,
) {
  const blocked = (op: DeviceOperation) => {
    if (pending?.has(`${key}:${op}`)) return true;
    const entry = props.commandActions?.get(key)?.get(op) ?? props.commands?.get(key);
    return entry?.operation === op && (entry.phase === "pending" || entry.phase === "uncertain");
  };
  return operation === "rename" ? blocked("rename") : blocked("keep") || blocked("revoke");
}

export function DeviceRows(
  props: DeviceWrites & {
    devices: Device[];
    ownKey?: string;
    now?: number;
    onRename?: (device: Device) => void;
    onRevoke?: (device: Device) => void;
    onKeep?: (device: Device) => void;
    manages?: (device: Device) => boolean;
    pendingSlots?: ReadonlySet<string>;
    onCheckCommand?: (key: string, operation?: DeviceOperation) => void;
    onDismissCommand?: (key: string, operation?: DeviceOperation) => void;
  },
) {
  const actionBlocked = (key: string, op: DeviceOperation) =>
    deviceActionBlocked(props, props.pendingSlots, key, op);
  const uncertain = (key: string): DeviceCommand | undefined => {
    const byKey = props.commandActions?.get(key);
    if (byKey) {
      for (const cmd of byKey.values()) {
        if (cmd.phase === "uncertain" && cmd.error) return cmd;
      }
      for (const cmd of byKey.values()) {
        if (cmd.phase === "uncertain") return cmd;
      }
    }
    const collapsed = props.commands?.get(key);
    return collapsed?.phase === "uncertain" ? collapsed : undefined;
  };
  return (
    <If
      when={props.devices.length > 0}
      else={
        <Text size="sm" tone="muted">
          {t("devices.none")}
        </Text>
      }
    >
      <ItemGroup label={t("devices.title")}>
        <Each of={props.devices} key={(device) => device.key}>
          {(device) => (
            <Item size="compact">
              <ItemMedia variant="icon">
                <NodeIcon os={device().os} browser={!device().app} />
              </ItemMedia>
              <ItemContent>
                <ItemTitle
                  text={
                    (device().app && device().node) || device().name || device().key.slice(0, 12)
                  }
                />
              </ItemContent>
              <If when={device().key === props.ownKey}>
                <ItemMeta>
                  <Text size="xs" tone="muted">
                    {t("devices.this")}
                  </Text>
                </ItemMeta>
              </If>
              <If when={deviceExpiry(device(), props.now ?? Date.now())}>
                <ItemMeta>
                  <Text size="xs" tone="muted">
                    {expiryLabel(device(), props.now ?? Date.now())}
                  </Text>
                </ItemMeta>
              </If>
              <If when={!!uncertain(device().key)}>
                <ItemMeta>
                  <Text size="xs" tone="muted">
                    {t("devices.uncertain")}
                  </Text>
                </ItemMeta>
              </If>
              <If when={props.onRename || props.onRevoke || props.onKeep}>
                <ItemActions>
                  <If
                    when={
                      !!uncertain(device().key) &&
                      !uncertain(device().key)?.recovery &&
                      props.onCheckCommand
                    }
                  >
                    <Button
                      variant="outline"
                      onPress={() =>
                        props.onCheckCommand?.(device().key, uncertain(device().key)?.operation)
                      }
                    >
                      {t("devices.checkAgain")}
                    </Button>
                  </If>
                  <If when={!!uncertain(device().key)?.error && props.onDismissCommand}>
                    <Button
                      variant="ghost"
                      onPress={() =>
                        props.onDismissCommand?.(device().key, uncertain(device().key)?.operation)
                      }
                    >
                      {t("devices.dismiss")}
                    </Button>
                  </If>
                  <DropdownMenu
                    trigger={
                      <IconButton
                        testID={`device-menu-${device().key}`}
                        icon="MoreHorizontal"
                        label={t("devices.more")}
                        size="sm"
                      />
                    }
                  >
                    <If when={device().temporary && props.onKeep}>
                      <DropdownMenuItem
                        testID={`device-keep-${device().key}`}
                        disabled={actionBlocked(device().key, "keep")}
                        onPress={() => props.onKeep?.(device())}
                      >
                        {t("devices.keep")}
                      </DropdownMenuItem>
                    </If>
                    <If when={!device().app && props.onRename}>
                      <DropdownMenuItem
                        testID={`device-rename-${device().key}`}
                        disabled={actionBlocked(device().key, "rename")}
                        onPress={() => props.onRename?.(device())}
                      >
                        {t("devices.renameMenu")}
                      </DropdownMenuItem>
                    </If>
                    <If when={props.onRevoke && (props.manages?.(device()) ?? true)}>
                      <DropdownMenuItem
                        testID={`device-revoke-${device().key}`}
                        variant="destructive"
                        disabled={actionBlocked(device().key, "revoke")}
                        onPress={() => props.onRevoke?.(device())}
                      >
                        {t("devices.revokeMenu")}
                      </DropdownMenuItem>
                    </If>
                  </DropdownMenu>
                </ItemActions>
              </If>
              <StatusMark
                tone={device().online ? "success" : "neutral"}
                label={t(device().online ? "devices.online" : "devices.offline")}
              />
            </Item>
          )}
        </Each>
      </ItemGroup>
    </If>
  );
}

function expiryLabel(device: Device, now: number): string {
  const expiry = deviceExpiry(device, now);
  if (!expiry) return "";
  if (expiry.kind === "temporary") {
    const time = expiry.hours ? `${expiry.hours} h` : `${expiry.minutes} min`;
    return `${time} ${t("devices.left")}`;
  }
  const date = new Date(expiry.at);
  return `${t("devices.expires")} ${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, "0")}-${String(date.getDate()).padStart(2, "0")}`;
}
