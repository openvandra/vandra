import { Uncertain } from "@openvandra/keywire/state";
import {
  AgentAppSidebarTitle,
  Badge,
  Field,
  FieldDialog,
  FieldError,
  FieldLabel,
  Input,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import type { NetworkSettingsSnapshot, RenameRequest } from "./client/network-settings.ts";
import { sharedText } from "./views/messages.ts";
import { validateNetworkName } from "./views/networkName.ts";
import { WriteRecoveryPanel } from "./views/WriteRecovery.tsx";

export function NetworkTitle(props: {
  name: string;
  available: boolean;
  onRename: (name: string) => RenameRequest;
  /** Reports outcomes arriving after the user closed the rename dialog. */
  onNotice?: (message: string) => void;
  // running is how many conversations run across the Network, as web's
  // sidebar shows at the end of its bar.
  running?: number;
}) {
  const open = signal(false);
  const value = signal("");
  const pending = signal(false);
  const error = signal("");
  const settings = signal<NetworkSettingsSnapshot | undefined>();
  const choices = () => settings()?.recoveries?.filter((item) => item.action === "rename");
  const blocked = () =>
    pending() || settings()?.pendingActions.has("rename") || !!choices()?.length;
  let unwatch: (() => void) | undefined;
  let disposed = false;
  let seq = 0;
  cleanup(() => {
    disposed = true;
    unwatch?.();
  });
  const save = async () => {
    if (blocked() || !props.available) return;
    const invalid = validateNetworkName(value());
    if (invalid) {
      error.set(sharedText(invalid));
      return;
    }
    const target = value();
    const currentSeq = ++seq;
    pending.set(true);
    error.set("");
    try {
      unwatch?.();
      const request = props.onRename(target);
      unwatch = request.watchRecovery?.(settings.set);
      await request;
      if (disposed || currentSeq !== seq) return;
      if (open()) open.set(false);
      else props.onNotice?.(`Renamed network to ${target}.`);
    } catch (cause) {
      if (disposed || currentSeq !== seq) return;
      const message = cause instanceof Error ? cause.message : String(cause);
      if (open() && (cause instanceof Uncertain || choices()?.length)) return;
      if (open()) error.set(message);
      else props.onNotice?.(message);
    } finally {
      if (!disposed && currentSeq === seq) pending.set(false);
    }
  };

  return (
    <View class="flex-1 min-w-0 flex-row items-center gap-2">
      <AgentAppSidebarTitle
        title={props.name || "Network"}
        accessibilityLabel={sharedText("network.rename")}
        onPress={() => {
          value.set(props.name);
          error.set("");
          open.set(true);
        }}
      />
      <If when={(props.running ?? 0) > 0}>
        <View class="ms-auto" accessibilityLabel={`${props.running} running`}>
          <Badge variant="secondary">
            <View class="size-2 shrink-0 rounded-full bg-success" />
            {String(props.running)}
          </Badge>
        </View>
      </If>
      <FieldDialog
        open={open()}
        onOpenChange={({ open: next }) => {
          open.set(next);
        }}
        title={sharedText("network.rename")}
        pending={pending()}
        canSave={props.available && !blocked()}
        onSave={save}
        labels={{ save: sharedText("dialog.save"), cancel: sharedText("dialog.cancel") }}
      >
        <If when={open()}>
          <WriteRecoveryPanel actions={choices()} connected={props.available} />
          <Field>
            <FieldLabel text={sharedText("network.name")} />
            <Input
              testID="rename-network"
              value={value()}
              onValueChange={(event) => {
                value.set(event.value);
                error.set("");
              }}
              onSubmit={save}
            />
            <If when={error()}>
              <FieldError>{error()}</FieldError>
            </If>
          </Field>
        </If>
      </FieldDialog>
    </View>
  );
}
