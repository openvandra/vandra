import { Uncertain } from "@openvandra/keywire/state";
import type { Exit, ExitStatus } from "@vandra/app";
import {
  AgentAppProjectSection,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "agentui/native";
import { cleanup, signal } from "nsh";
import { PreviousWrite } from "../client/device-commands.ts";
import type { WriteRecovery } from "../client/write-recovery.ts";
import { exitAddresses } from "./exitInputs.ts";
import { sharedText, t } from "./messages.ts";
import { WriteRecoveryPanel } from "./WriteRecovery.tsx";

/** Node-owned Exit configuration and last verified status. */
export function ExitSettings(props: {
  exits: readonly Exit[];
  statuses: readonly ExitStatus[];
  offNodes?: readonly string[];
  pending?: boolean;
  pendingActions?: ReadonlySet<string>;
  connected?: boolean;
  recoveries?: readonly WriteRecovery[];
  uncertain?: boolean;
  error?: string;
  onAdd?: (code: string, addresses: string[]) => Promise<void>;
  onRemove?: (id: string) => Promise<void>;
  onCheck?: () => void;
}) {
  const code = signal("");
  const addresses = signal("");
  const pendingSlots = signal<ReadonlySet<string>>(new Set());
  const error = signal("");
  let editVersion = 0;
  let submittedVersion: number | undefined;
  let disposed = false;
  cleanup(() => {
    disposed = true;
    code.set("");
    addresses.set("");
  });
  const clearSubmitted = () => {
    if (!disposed && editVersion === submittedVersion) {
      code.set("");
      addresses.set("");
    }
    submittedVersion = undefined;
  };
  const recovering = (key: string) => props.recoveries?.some((item) => item.action === key);
  const slotBusy = (key: string) =>
    pendingSlots().has(key) ||
    recovering(key) ||
    (props.pendingActions ? props.pendingActions.has(key) : !!props.pending) ||
    !!props.uncertain;
  const run = async (key: string, action: () => Promise<void>) => {
    if (slotBusy(key)) return;
    const next = new Set(pendingSlots());
    next.add(key);
    pendingSlots.set(next);
    error.set("");
    try {
      await action();
    } catch (cause) {
      if (disposed) return;
      if (
        (cause instanceof Uncertain || cause instanceof PreviousWrite) &&
        (recovering(key) || props.connected === false)
      )
        return;
      error.set(cause instanceof Error ? cause.message : String(cause));
    } finally {
      if (!disposed) {
        const after = new Set(pendingSlots());
        after.delete(key);
        pendingSlots.set(after);
      }
    }
  };
  const statusKey = (reach: string) =>
    reach === "revoked"
      ? "lending.revoked"
      : reach === "expired"
        ? "lending.expired"
        : reach === "reachable"
          ? "exits.reachable"
          : reach === "unreachable"
            ? "exits.unreachable"
            : "exits.unknown";
  return (
    <AgentAppProjectSection title={sharedText("exits.add")}>
      <WriteRecoveryPanel
        actions={props.recoveries ?? []}
        connected={!!props.connected}
        onSuccess={(action) => {
          if (action === "exit:add") clearSubmitted();
        }}
      />
      <FieldGroup>
        <If when={props.offNodes?.length}>
          <FieldDescription>
            {sharedText("exits.offNodes").replace("{nodes}", (props.offNodes ?? []).join(", "))}
          </FieldDescription>
        </If>
        <Field>
          <FieldLabel text={sharedText("exits.offer")} />
          <Input
            testID="exit-code"
            value={code()}
            disabled={!props.onAdd}
            onValueChange={(event) => {
              editVersion++;
              code.set(event.value.slice(0, 32768));
            }}
            placeholder="vandra-exit:…"
          />
          <FieldDescription>{sharedText("exits.disclosure")}</FieldDescription>
        </Field>
        <Field>
          <FieldLabel text={sharedText("exits.dialAddresses")} />
          <Input
            testID="exit-addresses"
            value={addresses()}
            disabled={!props.onAdd}
            onValueChange={(event) => {
              editVersion++;
              addresses.set(event.value.slice(0, 1024));
            }}
            placeholder="linux-box:7879"
          />
          <FieldDescription>{sharedText("exits.dialDescription")}</FieldDescription>
        </Field>
        <Button
          testID="exit-add"
          disabled={
            slotBusy("exit:add") || !props.onAdd || !code().trim() || !exitAddresses(addresses())
          }
          onPress={() => {
            const nextCode = code().trim();
            const nextAddresses = exitAddresses(addresses())!;
            void run("exit:add", async () => {
              submittedVersion = editVersion;
              await props.onAdd!(nextCode, nextAddresses);
              clearSubmitted();
            });
          }}
        >
          {sharedText("exits.add")}
        </Button>
        <ItemGroup>
          <Each of={props.exits.filter((exit) => !exit.removed)} key={(exit) => exit.id}>
            {(exit) => {
              const status = () => props.statuses.find((value) => value.id === exit().id);
              return (
                <Item>
                  <ItemContent>
                    <ItemTitle text={exit().host?.name || exit().id} />
                    <ItemDescription>
                      {sharedText(
                        exit().providers.length === 1 ? "exits.entry" : "exits.entries",
                      ).replace("{count}", String(exit().providers.length))}
                    </ItemDescription>
                    <ItemDescription>
                      {sharedText(statusKey(status()?.reachability ?? ""))}
                    </ItemDescription>
                    <If when={status()}>
                      <ItemDescription>
                        {sharedText("exits.usage")
                          .replace("{turns}", String(status()!.turns))
                          .replace("{input}", String(status()!.inputTokens))
                          .replace("{output}", String(status()!.outputTokens))}
                      </ItemDescription>
                    </If>
                  </ItemContent>
                  <If when={props.onRemove}>
                    <ItemActions>
                      <Button
                        variant="outline"
                        disabled={slotBusy(`exit:remove:${exit().id}`)}
                        onPress={() =>
                          void run(`exit:remove:${exit().id}`, () => props.onRemove!(exit().id))
                        }
                      >
                        {sharedText("exits.remove")}
                      </Button>
                    </ItemActions>
                  </If>
                </Item>
              );
            }}
          </Each>
        </ItemGroup>
        <If when={props.error || error()}>
          <FieldError>{props.error || error()}</FieldError>
        </If>
        <If when={props.uncertain}>
          <FieldError>{t("devices.uncertain")}</FieldError>
          <If when={props.onCheck}>
            <Button variant="outline" disabled={pendingSlots().size > 0} onPress={props.onCheck}>
              {t("devices.checkAgain")}
            </Button>
          </If>
        </If>
      </FieldGroup>
    </AgentAppProjectSection>
  );
}
