import { Uncertain } from "@openvandra/keywire/state";
import { type Engine, EXIT_NO_EXPIRY, type ExitGrant, type ExitParticipation } from "@vandra/app";
import {
  AgentAppProjectSection,
  Button,
  Checkbox,
  CopyButton,
  Dialog,
  DialogHeader,
  DialogTitle,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Icon,
  Input,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
  Switch,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { PreviousWrite } from "../client/device-commands.ts";
import { hex } from "../client/outbox.ts";
import type { WriteRecovery } from "../client/write-recovery.ts";
import { validLendingOffer } from "./lendingInputs.ts";
import { sharedText, t } from "./messages.ts";
import { WriteRecoveryPanel } from "./WriteRecovery.tsx";

/** Participation and grants come from the selected Node; callbacks submit its intents. */
export function LendingSettings(props: {
  participation?: ExitParticipation;
  grants: readonly ExitGrant[];
  engines: readonly Engine[];
  now: number;
  pending?: boolean;
  pendingActions?: ReadonlySet<string>;
  connected?: boolean;
  recoveries?: readonly WriteRecovery[];
  uncertain?: boolean;
  error?: string;
  onParticipation?: (off: boolean) => Promise<void>;
  onCreateOffer?: (
    entries: { agent: string; provider: string }[],
    expiresMs: bigint,
    label: string,
  ) => Promise<string>;
  onRevoke?: (id: Uint8Array) => Promise<void>;
  onCheck?: () => void;
}) {
  const open = signal(false);
  const selected = signal<string[]>([]);
  const label = signal("");
  const days = signal("7");
  const offer = signal("");
  const error = signal("");
  const pendingSlots = signal<ReadonlySet<string>>(new Set());
  let disposed = false;
  let generation = 0;
  const clear = () => {
    generation++;
    selected.set([]);
    label.set("");
    days.set("7");
    offer.set("");
    error.set("");
  };
  cleanup(() => {
    disposed = true;
    clear();
  });
  const recovered = (action: string, value: unknown) => {
    if (disposed || action !== "lending:offer" || typeof value !== "string") return;
    offer.set(value);
    open.set(true);
  };
  const recovering = (key: string) => props.recoveries?.some((item) => item.action === key);
  const slotBusy = (key: string) =>
    pendingSlots().has(key) ||
    recovering(key) ||
    (props.pendingActions ? props.pendingActions.has(key) : !!props.pending) ||
    !!props.uncertain;
  const enabled = () => props.participation?.off === false;
  const entries = () =>
    props.engines.flatMap((engine) => [
      ...(engine.own
        ? [
            {
              key: `${engine.agent}/`,
              label: `${engine.name} · ${sharedText("lending.own")}`,
              agent: engine.agent,
              provider: "",
              global: engine.bridgeGlobalInstructions,
            },
          ]
        : []),
      ...engine.providers.map((provider) => ({
        key: `${engine.agent}/${provider.id}`,
        label: `${engine.name} · ${provider.name}`,
        agent: engine.agent,
        provider: provider.id,
        global: engine.bridgeGlobalInstructions,
      })),
    ]);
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
  const valid = () =>
    validLendingOffer(
      label(),
      entries()
        .filter((entry) => selected().includes(entry.key))
        .map((entry) => entry.key),
      days(),
    );
  const state = (grant: ExitGrant) =>
    grant.revoked
      ? "lending.revoked"
      : Number(grant.expiresMs) <= props.now
        ? "lending.expired"
        : grant.caller.length
          ? "lending.active"
          : "lending.pending";
  return (
    <If when={props.participation}>
      <AgentAppProjectSection title={sharedText("lending.title")}>
        <WriteRecoveryPanel
          actions={
            props.recoveries?.filter(({ action }) => !open() || action !== "lending:offer") ?? []
          }
          connected={!!props.connected}
          onSuccess={recovered}
        />
        <ItemGroup>
          <Item>
            <ItemContent>
              <ItemTitle text={sharedText("exits.title")} />
              <ItemDescription>
                {sharedText(enabled() ? "exits.machineOn" : "exits.machineOff")}
              </ItemDescription>
            </ItemContent>
            <ItemActions>
              <Switch
                accessibilityLabel={sharedText("exits.title")}
                checked={enabled()}
                disabled={
                  slotBusy("lending:participation") ||
                  !!props.participation?.fixed ||
                  !props.onParticipation
                }
                onCheckedChange={(event) =>
                  void run("lending:participation", () => props.onParticipation!(!event.checked))
                }
              />
            </ItemActions>
          </Item>
          <Each of={props.grants}>
            {(grant) => (
              <Item>
                <ItemContent>
                  <ItemTitle text={grant().label} />
                  <ItemDescription>
                    {grant()
                      .entries.map(
                        (entry) =>
                          entries().find(
                            (candidate) =>
                              candidate.agent === entry.agent &&
                              candidate.provider === entry.provider,
                          )?.label ??
                          `${entry.agent} · ${entry.provider || sharedText("lending.own")}`,
                      )
                      .join(", ")}
                  </ItemDescription>
                  <ItemDescription>
                    {sharedText("lending.usage")
                      .replace("{turns}", String(grant().turns))
                      .replace("{input}", String(grant().inputTokens))
                      .replace("{output}", String(grant().outputTokens))}
                  </ItemDescription>
                  <ItemDescription>
                    {sharedText(state(grant()))} ·{" "}
                    {grant().expiresMs === EXIT_NO_EXPIRY
                      ? sharedText("lending.noExpiry")
                      : sharedText("lending.expires").replace(
                          "{date}",
                          new Date(Number(grant().expiresMs)).toLocaleDateString(),
                        )}
                  </ItemDescription>
                </ItemContent>
                <If when={props.onRevoke}>
                  <ItemActions>
                    <Button
                      testID={`lending-revoke-${hex(grant().id)}`}
                      variant="outline"
                      disabled={
                        slotBusy(`lending:revoke:${hex(grant().id)}`) ||
                        grant().revoked ||
                        !enabled()
                      }
                      onPress={() =>
                        void run(`lending:revoke:${hex(grant().id)}`, () =>
                          props.onRevoke!(grant().id),
                        )
                      }
                    >
                      {sharedText("lending.revoke")}
                    </Button>
                  </ItemActions>
                </If>
              </Item>
            )}
          </Each>
          <If when={enabled() && entries().length && props.onCreateOffer}>
            <Item
              pressable
              testID="lending-open"
              size="compact"
              onPress={() => {
                clear();
                open.set(true);
              }}
            >
              <ItemMedia variant="icon">
                <Icon name="PlusSign" tone="muted" />
              </ItemMedia>
              <ItemContent>
                <ItemTitle text={sharedText("lending.create")} />
              </ItemContent>
              <ItemMedia variant="icon">
                <Icon name="ArrowRight01" tone="muted" />
              </ItemMedia>
            </Item>
          </If>
        </ItemGroup>
        <Dialog
          open={open()}
          onOpenChange={(event) => {
            open.set(event.open);
            if (!event.open) clear();
          }}
        >
          <DialogHeader>
            <DialogTitle text={sharedText("lending.create")} />
          </DialogHeader>
          <WriteRecoveryPanel
            actions={props.recoveries?.filter(({ action }) => action === "lending:offer") ?? []}
            connected={!!props.connected}
            onSuccess={recovered}
          />
          <FieldGroup>
            <Field orientation="responsive">
              <FieldLabel text={sharedText("lending.label")} />
              <Input
                testID="lending-label"
                value={label()}
                onValueChange={(event) => label.set(event.value.slice(0, 64))}
                placeholder={sharedText("lending.labelPlaceholder")}
              />
            </Field>
            <Each of={entries()} key={(entry) => entry.key}>
              {(entry) => (
                <Field orientation="horizontal">
                  <Checkbox
                    testID={`lending-entry:${entry().key}`}
                    accessibilityLabel={entry().label}
                    checked={selected().includes(entry().key)}
                    onCheckedChange={(event) =>
                      selected.set(
                        event.checked
                          ? [...selected(), entry().key]
                          : selected().filter((key) => key !== entry().key),
                      )
                    }
                  />
                  <View class="gap-1">
                    <FieldLabel text={entry().label} />
                    <If when={selected().includes(entry().key) && entry().global}>
                      <FieldDescription>{sharedText("lending.global")}</FieldDescription>
                    </If>
                  </View>
                </Field>
              )}
            </Each>
            <Field orientation="responsive">
              <FieldLabel text={sharedText("lending.days")} />
              <Input value={days()} onValueChange={(event) => days.set(event.value.slice(0, 3))} />
            </Field>
            <Field>
              <Button
                testID="lending-create"
                disabled={slotBusy("lending:offer") || !valid() || !props.onCreateOffer}
                onPress={() =>
                  void run("lending:offer", async () => {
                    const current = generation;
                    const chosen = entries()
                      .filter((entry) => selected().includes(entry.key))
                      .map(({ agent, provider }) => ({ agent, provider }));
                    const code = await props.onCreateOffer!(
                      chosen,
                      BigInt(Date.now() + Number(days()) * 86400000),
                      label().trim(),
                    );
                    if (!disposed && open() && current === generation) offer.set(code);
                  })
                }
              >
                {sharedText("lending.create")}
              </Button>
              <FieldDescription>{sharedText("lending.offerExpiry")}</FieldDescription>
            </Field>
            <If when={offer()}>
              <Field>
                <FieldLabel text={sharedText("exits.offer")} />
                <Input value={offer()} readOnly />
                <CopyButton value={offer()} />
              </Field>
            </If>
            <If when={error()}>
              <FieldError>{error()}</FieldError>
            </If>
          </FieldGroup>
        </Dialog>
        <If when={!open() && (props.error || error())}>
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
      </AgentAppProjectSection>
    </If>
  );
}
